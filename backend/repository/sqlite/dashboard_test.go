package sqlite

import (
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/tasklist"
)

func TestDashboardActivity(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO runtime_connections(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','now','now');
	WITH RECURSIVE ids(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM ids WHERE n<37)
	INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at)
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
