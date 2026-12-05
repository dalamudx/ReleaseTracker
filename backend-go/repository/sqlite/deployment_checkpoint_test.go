package sqlite

import (
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Start with a real Go fetch/dispatch task. Only runtime evidence and the explicit approved plan are synthetic.
func checkWriteBoundary(t *testing.T, parent *Queue, dir string, taskID int64, now time.Time) {
	t.Helper()
	ctx := t.Context()
	copyDir := cloneFetchSnapshot(t, parent, dir)
	q, e := OpenQueue(ctx, copyDir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	q.now = func() time.Time { return now }
	c := take(t, q, "deploy", 1, taskID)
	raw := string(c.Payload)
	p, e := materialJSON(&raw)
	if e != nil {
		t.Fatal(e)
	}
	ev := deployplan.Evidence{Runtime: "offline", Target: "nginx-fixture", Recovery: "container_config", Configuration: fields{"current_image": "nginx:0.9"}}
	review, e := deployplan.ReviewTask(c.ID, p, ev)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `INSERT INTO managed_targets(target_id,executor_id,identity_key,created_at,updated_at) VALUES('fixture',1,?,0,0)`, review.IdentityKey)
	execQueue(t, q, `INSERT INTO deployment_plans(task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_by,approved_at) VALUES(?,1,'fixture',?,?,?,'{}','approved','fixture',0,?,'fixture-admin',1)`, c.ID, review.Fingerprint, review.IdentityKey, review.EvidenceHash, epoch(now)+3600)
	if n, e := q.StartAttempt(ctx, *c); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	run, e := q.PrepareDeploymentRun(ctx, *c, ev)
	if e != nil {
		t.Fatal(e)
	}
	base := json.RawMessage(`{"target":"fixture-before"}`)
	for _, v := range []struct{ name, sql string }{
		{"new desired revision", `UPDATE executor_desired_state SET desired_state_revision='changed'`},
		{"executor drift", `UPDATE executors SET description='changed' WHERE id=1`},
		{"disabled connection", `UPDATE runtime_connections SET enabled=0 WHERE id=1`},
		{"revoked approval", `UPDATE deployment_plans SET state='cancelled'`},
		{"operator restore review", `INSERT INTO settings(key,value,updated_at) VALUES('restore.review_required','1','now')`},
		{"lease lost", `UPDATE tasks SET owner='replacement' WHERE state='running'`},
		{"active recovery", `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,state,owner,due_at,created_at,updated_at,max_retries,attempts) VALUES('recover','other','recover:fixture','fixture','{}','running','other',0,0,0,0,0)`},
	} {
		t.Run(v.name, func(t *testing.T) {

			alt, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, copyDir))
			if e != nil {
				t.Fatal(e)
			}
			defer alt.Close()
			alt.now = q.now
			execQueue(t, alt, v.sql)
			if _, e = alt.CheckpointDeploymentWrite(ctx, *c, run, ev, base); e == nil {
				t.Fatal("unsafe write receipt")
			}
			eqQuery(t, alt, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
		})
	}
	if _, e = q.CheckpointDeploymentWrite(ctx, *c, run+1, ev, base); e == nil {
		t.Fatal("wrong run")
	}
	if _, e = q.CheckpointDeploymentWrite(ctx, *c, run, ev, nil); e == nil {
		t.Fatal("missing readiness baseline")
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	receipts := make(chan DeploymentWrite, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := q.CheckpointDeploymentWrite(ctx, *c, run, ev, base)
			if e == nil {
				receipts <- v
			}
			results <- e
		}()
	}
	wg.Wait()
	close(results)
	won := 0
	for e := range results {
		if e == nil {
			won++
		}
	}
	if won != 1 {
		t.Fatal("write receipt count", won)
	}
	eqQuery(t, q, "true:fixture-before", `SELECT json_type(result,'$.mutation_started')||':'||json_extract(payload,'$.readiness_baseline.target') FROM tasks WHERE id=?`, c.ID)
	checkReadinessHandoff(t, q, copyDir, <-receipts, now)
	if ok, e := q.Finish(ctx, *c, Completion{State: "retry_wait"}); ok || !errors.Is(e, errAlreadyStarted) {
		t.Fatal("write requeued", e)
	}
	alt, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, copyDir))
	if e != nil {
		t.Fatal(e)
	}
	defer alt.Close()
	alt.now = q.now
	if ok, e := alt.Finish(ctx, *c, Completion{State: "needs_attention", Result: json.RawMessage(`{"mutation_started":false}`)}); !ok || e != nil {
		t.Fatal(e)
	}
	eqQuery(t, alt, "true", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
	q.Close()
	restarted, e := OpenQueue(ctx, copyDir)
	if e != nil {
		t.Fatal(e)
	}
	defer restarted.Close()
	restarted.now = func() time.Time { return now.Add(2 * time.Hour) }
	if _, e = restarted.RecoverExpired(ctx, true); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, restarted, "needs_attention:"+strconv.FormatInt(run, 10), `SELECT state||':'||json_extract(result,'$.run_id') FROM tasks WHERE id=?`, c.ID)
	if next, e := restarted.Claim(ctx, "deploy", time.Minute, 1); next != nil || e != nil {
		t.Fatal("replayed after restart", e)
	}
}
