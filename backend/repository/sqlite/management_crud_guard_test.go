package sqlite

import (
	"errors"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/executormgmt"
)

func TestManagementResolveTaskRollback(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','now','now');
		INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture',1,'immediate','{}','now','now');
		INSERT INTO executor_run_history(id,executor_id,status,started_at,created_at) VALUES(1,1,'running','now','now');
		INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES(1,'deploy','fixture','one','fixture','needs_attention','{"executor_id":1}','{"run_id":9007199254740993}',0,1,0,0,0,0)`)
	check := func(conflict bool) {
		t.Helper()
		err := q.ResolveTask(t.Context(), 1, "admin")
		if err == nil || errors.Is(err, executormgmt.ErrConflict) != conflict {
			t.Fatalf("unexpected resolution error: %v", err)
		}
		eqQuery(t, q, "needs_attention", `SELECT state FROM tasks WHERE id=1 AND json_extract(result,'$.manual_resolution') IS NULL`)
		eqQuery(t, q, "running", `SELECT status FROM executor_run_history WHERE id=1 AND finished_at IS NULL`)
	}
	execQueue(t, q, `ALTER TABLE tasks RENAME COLUMN owner TO missing_owner`)
	check(false)
	execQueue(t, q, `ALTER TABLE tasks RENAME COLUMN missing_owner TO owner; ALTER TABLE executor_snapshots RENAME COLUMN locked TO missing_locked`)
	check(false)
	execQueue(t, q, `ALTER TABLE executor_snapshots RENAME COLUMN missing_locked TO locked;
		INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,owner,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES(2,'recover','fixture','two','fixture','running','{"executor_id":1}','worker',0,1,0,0,0,0)`)
	check(true)
	execQueue(t, q, `DELETE FROM tasks WHERE id=2; CREATE TRIGGER refuse_run BEFORE UPDATE ON executor_run_history BEGIN SELECT RAISE(ABORT,'failed run write'); END`)
	check(false)
	execQueue(t, q, `DROP TRIGGER refuse_run`)
	if err := q.ResolveTask(t.Context(), 1, "admin"); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "failed:admin", `SELECT state||':'||json_extract(result,'$.manual_resolution.actor') FROM tasks WHERE id=1 AND json_extract(result,'$.run_id')=9007199254740993`)
	eqQuery(t, q, "failed", `SELECT status FROM executor_run_history WHERE id=1 AND finished_at IS NOT NULL`)
}

func TestManagementDeleteConnectionChecksReferences(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'jump','ssh','{}','now','now'),(2,'host','ssh','{"proxy_connection_id":1}','now','now')`)
	if _, err := q.DeleteDeploymentEnvironment(t.Context(), 1); !errors.Is(err, executormgmt.ErrConflict) {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE deployment_environments SET config='invalid' WHERE id=2`)
	if _, err := q.DeleteDeploymentEnvironment(t.Context(), 1); err == nil || errors.Is(err, executormgmt.ErrConflict) {
		t.Fatalf("proxy query error lost: %v", err)
	}
	eqQuery(t, q, "jump", `SELECT name FROM deployment_environments WHERE id=1`)
	execQueue(t, q, `UPDATE deployment_environments SET config='{}' WHERE id=2;
		INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','ssh',1,'fixture',0,'immediate','{}','now','now')`)
	if _, err := q.DeleteDeploymentEnvironment(t.Context(), 1); !errors.Is(err, executormgmt.ErrConflict) {
		t.Fatal(err)
	}
	execQueue(t, q, `DELETE FROM executors WHERE id=1`)
	if name, err := q.DeleteDeploymentEnvironment(t.Context(), 1); err != nil || name != "jump" {
		t.Fatal(name, err)
	}
}
