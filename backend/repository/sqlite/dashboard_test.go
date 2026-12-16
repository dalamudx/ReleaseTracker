package sqlite

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/tasklist"
	"github.com/gin-gonic/gin"
)

func TestDashboardActivity(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','now','now');
	WITH RECURSIVE ids(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM ids WHERE n<37)
	INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at)
	SELECT n,'executor-'||n,'docker',1,'fixture',n<=25,'immediate','{}','now','now' FROM ids;
	INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(91,'disabled',0,'now','now'),(92,'retry',1,'now','now'),(93,'failed',1,'now','now');
	INSERT INTO tracker_status(name,type,error) VALUES('disabled','github','fetch_failed'),('retry','github','fetch_failed'),('failed','github','fetch_failed');
	INSERT INTO executor_run_history(id,executor_id,from_version,to_version,status,started_at,created_at) VALUES(42,1,'1.0','2.0','success','now','now'),(43,1,'nginx:stable','nginx:stable','failed','now','now');
	UPDATE executor_run_history SET diagnostics='{"same_tag_update":true}' WHERE id=43;
	INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at,result) VALUES
	(1,'deploy','1','a','old','failed','{"executor_id":1}',0,1,0,0,0,9,'{"run_id":43}'),
	(2,'recover','1','b','ok','succeeded','{"executor_id":1}',0,1,0,0,0,10,'{"run_id":42}'),
	(3,'deploy','2','c','failed','failed','{"executor_id":2}',0,1,0,0,0,3,NULL),
	(4,'deploy','3','d','review','queued','{"executor_id":3}',0,1,1,0,0,4,NULL),
	(5,'deploy','4','e','blocked','queued','{"executor_id":4}',0,1,1,0,0,5,'{"deployment_plan_state":"blocked"}'),
	(6,'recover','5','f','verify','needs_attention','{"executor_id":5}',0,1,0,0,0,6,NULL),
	(7,'fetch','tracker:92','g','retry','retry_wait','{}',1,1,0,0,0,11,NULL),
	(8,'fetch','tracker:90','h','fetch','running','{}',1,1,0,0,0,12,NULL);`)
	s, err := q.GetReleaseStats(t.Context(), q.now())
	if err != nil || s.TotalExecutors != 37 || s.EnabledExecutors != 25 || s.FailedTrackers != 1 || s.EnabledTrackers != 2 || s.PendingApprovals != 1 || s.FailedExecutions != 1 || s.NeedsAttention != 2 || s.RunningTasks != 1 {
		t.Fatalf("dashboard %+v: %v", s, err)
	}
	runs := s.RecentExecutions
	if len(runs) != 5 || runs[0].ToVersion != "2.0" || runs[0].Kind != "recover" || runs[0].SameTagUpdate || !runs[1].SameTagUpdate || runs[2].State != "needs_attention" || runs[3].State != "blocked" {
		t.Fatalf("unexpected executions: %+v", runs)
	}
	for category, want := range map[string]int{"approval": 1, "attention": 2, "unresolved": 1, "running": 1} {
		items, total, err := q.PreviewReader().ListTasks(t.Context(), tasklist.Filter{Category: &category, IncludeTotal: true, Limit: 10})
		if err != nil || total != want || len(items) != want {
			t.Fatalf("%s: %d %v", category, total, err)
		}
	}
}

func TestExecutionFailureLifecycle(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	token := fixtureApprover(t, q)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','now','now');
	INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at)
	VALUES(1,'nginx','docker',1,'fixture',1,'immediate','{}','now','now');
	INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at,result) VALUES
	(1,'deploy','1','a','nginx','failed','{"executor_id":1}',0,1,0,0,1,1,NULL),
	(2,'deploy','1','b','nginx','failed','{"executor_id":1}',0,1,0,0,2,2,'{"run_id":22}'),
	(3,'recover','1','c','nginx','queued','{"executor_id":1}',0,1,0,0,3,3,NULL)`)
	category := "unresolved"
	check := func(id int64, status string) {
		t.Helper()
		s, err := q.GetReleaseStats(ctx, q.now())
		if err != nil || s.FailedExecutions != boolInt(id != 0) || s.FailuresInFlight != boolInt(status == "processing") {
			t.Fatalf("stats: %+v, %v", s, err)
		}
		items, total, err := q.PreviewReader().ListTasks(ctx, tasklist.Filter{Category: &category, IncludeTotal: true, Limit: 10})
		if err != nil || total != s.FailedExecutions || len(items) != total || id != 0 && (items[0].ID != id || items[0].FailureStatus != status) {
			t.Fatalf("expected #%d %s, got %+v (%d): %v", id, status, items, total, err)
		}
	}
	check(2, "processing")
	for _, state := range []string{"running", "retry_wait"} {
		execQueue(t, q, `UPDATE tasks SET state=? WHERE id=3`, state)
		check(2, "processing")
	}
	execQueue(t, q, `UPDATE tasks SET state='queued',approval_pending=1 WHERE id=3`)
	check(2, "open")
	for _, state := range []string{"cancelled", "superseded", "skipped", "no_change", "needs_attention"} {
		execQueue(t, q, `UPDATE tasks SET state=?,approval_pending=0 WHERE id=3`, state)
		check(2, "open")
	}
	execQueue(t, q, `UPDATE tasks SET state='running',payload='{"executor_id":1,"action":"readiness_recheck","observation_task_id":2}' WHERE id=3`)
	check(2, "processing")
	execQueue(t, q, `UPDATE tasks SET state='failed' WHERE id=3`)
	check(2, "open")
	execQueue(t, q, `UPDATE tasks SET state='succeeded',payload='{"executor_id":1,"action":"readiness_recheck","observation_task_id":1}' WHERE id=3`)
	check(2, "open")
	execQueue(t, q, `UPDATE executors SET enabled=0`)
	check(0, "")
	execQueue(t, q, `UPDATE executors SET enabled=1`)
	if _, err := q.ClearFinishedTasks(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	check(2, "open")
	if _, total, err := q.PreviewReader().ListTasks(ctx, tasklist.Filter{IncludeTotal: true, Limit: 10}); err != nil || total != 0 {
		t.Fatalf("cleared items visible in queue: %d, %v", total, err)
	}
	r := gin.New()
	controller.RegisterTaskCommands(r, q)
	resolve := func(id, body string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/tasks/"+id+"/resolve-failure", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("resolve: %d, want %d: %s", w.Code, want, w.Body)
		}
	}
	resolve("1", `{}`, 409)
	resolve("2", `{"note":"`+strings.Repeat("a", 501)+`"}`, 422)
	execQueue(t, q, `UPDATE settings SET value='78' WHERE key='system.admin_user_id'`)
	resolve("2", `{}`, 403)
	execQueue(t, q, `UPDATE settings SET value='77' WHERE key='system.admin_user_id'`)
	resolve("2", `{"note":"  Verified nginx  "}`, 200)
	resolve("2", `{}`, 409)
	check(0, "")
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE id=2 AND state='failed' AND updated_at=2 AND json_extract(result,'$.run_id')=22
	AND json_extract(result,'$.failure_resolution.actor')!='' AND json_extract(result,'$.failure_resolution.at')>0 AND json_extract(result,'$.failure_resolution.note')='Verified nginx'`)
	execQueue(t, q, `UPDATE tasks SET state='failed',payload='{"executor_id":1}',cleared_at=NULL WHERE id=3`)
	check(3, "open")
	// A delayed deployment can run after a newer queue entry.
	execQueue(t, q, `INSERT INTO task_attempts(task_id,attempt,owner,started_at,state) VALUES(1,1,'worker',4,'failed')`)
	check(1, "open")
	execQueue(t, q, `UPDATE tasks SET state='succeeded' WHERE id=1`)
	check(0, "")
}
