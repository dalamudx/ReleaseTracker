package sqlite

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/tasklist"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

func requestRunNow(t *testing.T, q *Queue, token string, id int64, status int) {
	t.Helper()
	r := gin.New()
	controller.RegisterTaskCommands(r, q)
	req := httptest.NewRequest("POST", fmt.Sprintf("/api/tasks/%d/run-now", id), nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	r.ServeHTTP(res, req)
	if res.Code != status {
		t.Fatalf("HTTP %d, want %d: %s", res.Code, status, res.Body.String())
	}
	if status == 202 {
		var got taskmgmt.Receipt
		if json.Unmarshal(res.Body.Bytes(), &got) != nil || got.ID != id || got.State != "queued" {
			t.Fatal(res.Body.String())
		}
	}
}

func TestRunNowEligibilityAndPriority(t *testing.T) {
	q, token, _ := runExecutorFixture(t)
	ctx := t.Context()
	now := time.Now()
	q.now = func() time.Time { return now }
	seedQueuedDeploy(t, q, "older", `{"executor_id":2}`, now.Add(-time.Minute))
	r, err := q.RunExecutor(ctx, token, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []any{nil, "admission_evidence_unavailable", "target_awaiting_readiness"} {
		execQueue(t, q, `UPDATE tasks SET error_code=?,due_at=? WHERE id=?`, reason, epoch(now.Add(time.Minute)), r.ID)
		d, err := q.TaskDetail(ctx, r.ID)
		if err != nil || d.CanRunNow {
			t.Fatal(reason, d, err)
		}
		requestRunNow(t, q, token, r.ID, 409)
	}
	execQueue(t, q, `UPDATE tasks SET due_at=?,error_code=NULL WHERE id=?`, epoch(now), r.ID)
	execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_name','changed')`)
	requestRunNow(t, q, token, r.ID, 409)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE run_now_requested_at IS NOT NULL`)
	execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_name','nginx')`)
	requestRunNow(t, q, token, r.ID, 202)
	take(t, q, "deploy", 1, r.ID)
}

func TestRunNowCannotBlockIndependentWork(t *testing.T) {
	q, _ := newTestQueue(t)
	now := time.Now()
	a := "deployment-mutations:engine:" + strings.Repeat("a", 64)
	b := "deployment-mutations:engine:" + strings.Repeat("b", 64)
	active := seedQueuedDeploy(t, q, a, `{"executor_id":1}`, now)
	take(t, q, "deploy", 2, active)
	waiting := seedQueuedDeploy(t, q, a, `{"executor_id":2}`, now)
	execQueue(t, q, `UPDATE tasks SET run_now_requested_at=1 WHERE id=?`, waiting)
	other := seedQueuedDeploy(t, q, b, `{"executor_id":3}`, now)
	take(t, q, "deploy", 1, 0)
	take(t, q, "deploy", 2, other)
	take(t, q, "deploy", 3, 0)
}

func TestLatestMutationUsesWriteOrder(t *testing.T) {
	q, _ := newTestQueue(t)
	now := time.Now()
	deploy := seedQueuedDeploy(t, q, "deployment-mutations", `{"executor_id":1}`, now)
	recoverID := seedQueuedDeploy(t, q, "deployment-mutations", `{"executor_id":1}`, now)
	execQueue(t, q, `UPDATE tasks SET kind='recover' WHERE id=?`, recoverID)
	for _, id := range []int64{recoverID, deploy} {
		execQueue(t, q, `INSERT INTO task_attempts(task_id,attempt,owner,started_at,state) VALUES(?,1,'worker',1,'succeeded')`, id)
		if id == deploy {
			eqQuery(t, q, fmt.Sprint(recoverID), latestMutation, 1)
		}
		execQueue(t, q, `UPDATE tasks SET state='succeeded',attempts=1,result='{"mutation_started":true}' WHERE id=?`, id)
		eqQuery(t, q, fmt.Sprint(id), latestMutation, 1)
	}
}

func TestApprovalAfterWindowCloses(t *testing.T) {
	q, token, _ := runExecutorFixture(t)
	ctx := t.Context()
	now := time.Date(2025, 1, 6, 10, 59, 0, 0, time.UTC)
	q.now = func() time.Time { return now }
	execQueue(t, q, `UPDATE executors SET update_mode='maintenance_window',maintenance_window='{"start_time":"10:00","end_time":"11:00","days_of_week":[0]}'`)
	replayDesired(t, q, 1, "edge", true)
	id, err := q.DispatchDesired(ctx, now)
	if err != nil || id == 0 {
		t.Fatal(id, err)
	}
	c := take(t, q, "deploy", 1, id)
	ev := deployplan.Evidence{Runtime: "offline", Target: "nginx-fixture", Recovery: "container_config", Configuration: fields{"current_image": "nginx:0.9"}}
	plan, err := q.StageDeployment(ctx, *c, ev)
	if err != nil || plan == nil {
		t.Fatal(plan, err)
	}
	now = now.Add(2 * time.Minute)
	if err = q.ApproveReviewedDeployment(ctx, token, id, plan.ID, plan.Fingerprint, ev); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "maintenance_window", `SELECT error_code FROM tasks WHERE id=? AND due_at>? AND NOT approval_pending`, id, epoch(now))
	take(t, q, "deploy", 1, 0)
	execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.timezone','Atlantic/Azores','now')`)
	if got, err := q.DispatchDesired(ctx, now); err != nil || got != id {
		t.Fatal(got, err)
	}
	take(t, q, "deploy", 1, id)
}

func TestRunTaskNowWindowApprovalAndRestart(t *testing.T) {
	q, token, _ := runExecutorFixture(t)
	ctx := t.Context()
	now := time.Date(2025, 1, 6, 9, 0, 0, 0, time.UTC)
	q.now = func() time.Time { return now }
	execQueue(t, q, `UPDATE executors SET update_mode='maintenance_window',maintenance_window='{"start_time":"10:00","end_time":"11:00","days_of_week":[0]}'`)
	replayDesired(t, q, 1, "edge", true)
	id, err := q.DispatchDesired(ctx, now)
	if err != nil || id == 0 {
		t.Fatal(id, err)
	}
	c := take(t, q, "deploy", 1, id)
	ev := deployplan.Evidence{Runtime: "offline", Target: "nginx-fixture", Recovery: "container_config", Configuration: fields{"current_image": "nginx:0.9"}}
	if plan, err := q.StageDeployment(ctx, *c, ev); err != nil || plan != nil {
		t.Fatal(plan, err)
	}
	take(t, q, "deploy", 1, 0)
	items, _, err := q.ListTasks(ctx, tasklist.Filter{Limit: 1})
	if err != nil || len(items) != 1 || !items[0].CanRunNow {
		t.Fatal(items, err)
	}
	requestRunNow(t, q, "", id, 401)
	execQueue(t, q, `UPDATE executor_desired_state SET pending=0`)
	requestRunNow(t, q, token, id, 409)
	eqQuery(t, q, "maintenance_window", `SELECT error_code FROM tasks WHERE id=? AND run_now_requested_at IS NULL`, id)
	execQueue(t, q, `UPDATE executor_desired_state SET pending=1`)
	requestRunNow(t, q, token, id+1, 404)
	requestRunNow(t, q, token, id, 202)
	stamp := epoch(now)
	now = now.Add(time.Minute)
	requestRunNow(t, q, token, id, 202)
	if len(q.wake) != 1 {
		t.Fatal("expected one coalesced wake")
	}
	d, err := q.TaskDetail(ctx, id)
	if err != nil || d.CanRunNow || d.RunNowRequestedAt == nil || *d.RunNowRequestedAt != stamp || d.RunNowRequestedBy == nil || *d.RunNowRequestedBy == "" || d.DueAt != stamp || d.ErrorCode != nil {
		t.Fatal(d, err)
	}
	if got, err := q.DispatchDesired(ctx, now); err != nil || got != id {
		t.Fatal(got, err)
	}
	claimed := take(t, q, "deploy", 1, id)
	if string(c.Payload) != string(claimed.Payload) {
		t.Fatal("changed frozen payload")
	}
	requestRunNow(t, q, token, id, 409)
	if n, err := q.RecoverExpired(ctx, true); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	c = take(t, q, "deploy", 1, id)
	plan, err := q.StageDeployment(ctx, *c, ev)
	if err != nil || plan == nil || plan.State != "pending" {
		t.Fatal(plan, err)
	}
	requestRunNow(t, q, token, id, 409)
	take(t, q, "deploy", 1, 0)
	if err = q.ApproveReviewedDeployment(ctx, token, id, plan.ID, plan.Fingerprint, ev); err != nil {
		t.Fatal(err)
	}
	c = take(t, q, "deploy", 1, id)
	if n, err := q.StartAttempt(ctx, *c); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	run, err := q.PrepareDeploymentRun(ctx, *c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.CheckpointDeploymentWrite(ctx, *c, run, ev, json.RawMessage(`{"target":"before"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = q.RecoverExpired(ctx, true); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "needs_attention", `SELECT state FROM tasks WHERE id=?`, id)
	eqQuery(t, q, "1", `SELECT count(*) FROM task_triggers WHERE task_id=?`, id)
}
