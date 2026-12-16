package sqlite

import (
	"context"
	"testing"
	"time"
)

func TestLegacyHelmReadinessRecheck(t *testing.T) {
	for _, tc := range []struct{ name, before, after, want string }{
		{"current", "", "", "healthy"},
		{"missing", `UPDATE tasks SET payload=json_remove(payload,'$.targets[0].chart_version') WHERE id=1`, "", "unsupported"},
		{"incomplete workloads", `UPDATE deployment_observations SET verification=json_set(verification,'$.target.workloads',json('{}'))`, "", "unsupported"},
		{"wrong baseline", `UPDATE deployment_observations SET verification=json_set(verification,'$.baseline.release.version',33)`, "", "unsupported"},
		{"changed workload scope", `UPDATE executors SET target_ref=json_set(target_ref,'$.workloads[0].name','other')`, "", "superseded"},
		{"digest", `UPDATE executors SET target_ref=json_set(target_ref,'$.chart_digest',printf('%064d',2))`, "", "superseded"},
		{"newer", `INSERT INTO executor_run_history(executor_id,started_at,status,created_at) VALUES(1,'2026-01-02','success','2026-01-02')`, "", "superseded"},
		{"rebind", "", `UPDATE executors SET target_ref=json_set(target_ref,'$.namespace','other')`, "superseded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			q, _ := newTestQueue(t)
			q.now = func() time.Time { return time.Unix(10, 0) }
			execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,created_at,updated_at) VALUES(1,'test','kubernetes','2026-01-01','2026-01-01');
INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,tracker_source_id,update_mode,target_ref,created_at,updated_at)
VALUES(1,'test','kubernetes',1,'test',8,'manual',json_set('{"mode":"helm_release","namespace":"test","release_name":"fixture","chart_name":"chart","chart_revision":37,"chart_version":"2","workloads":[{"kind":"Deployment","name":"app"}]}','$.chart_digest','sha256:'||printf('%064d',1)),'2026-01-01','2026-01-01');
INSERT INTO executor_status(executor_id,last_result,updated_at) VALUES(1,'failed','2026-01-01');
INSERT INTO executor_run_history(id,executor_id,started_at,finished_at,status,to_version,created_at) VALUES(1,1,'2026-01-01T00:00:00','2026-01-01T00:10:00','failed','2','2026-01-01');
INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,payload,state,max_retries,due_at,created_at,updated_at,result) VALUES
(1,'deploy','readiness:1','one','test',json_set('{"executor_id":1,"targets":[{"source_id":8,"chart_version":"2"}]}','$.targets[0].chart_digest',printf('%064d',1)),'failed',0,0,0,0,'{"run_id":1,"mutation_complete":true,"health_check":{"outcome":"timeout"}}'),
(2,'recover','readiness:2','two','test','{"executor_id":1,"action":"readiness_recheck","observation_task_id":1}','running',0,0,0,0,'{"run_id":1,"readiness_recheck":true}');
INSERT INTO task_attempts(task_id,attempt,owner,started_at,state) VALUES(2,1,'worker',1,'running');
INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at,state,outcome)
SELECT 1,1,1,'test',json_set('{"id":1,"deployment_environment_id":1,"deployment_environment_type":"kubernetes","tracker_source_id":8,"health_check":{"readiness_interval_seconds":5,"readiness_attempt_timeout_seconds":10}}','$.target_ref',json_set(target_ref,'$.chart_version','1','$.chart_revision',36)),
'{"baseline":{"kind":"helm_release","release":{"version":36}},"target":{"kind":"helm_release","release":{"version":37},"workloads":{"Deployment/app":{}}},"to_version":"2"}',
'{"status":"success","to_version":"2"}',0,5,0,'completed','timeout' FROM executors WHERE id=1;
INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at)
SELECT 2,1,1,'test',executor_config,verification,json_set(finalization,'$.recheck_of',1),6,606,6 FROM deployment_observations WHERE task_id=1;`)
			if tc.before != "" {
				execQueue(t, q, tc.before)
			}
			ok, err := q.ObserveReadiness(ctx, func(_ context.Context, _ fields, v fields) (fields, error) {
				if tc.before != "" || v["legacy_helm_chart_version"] != "2" {
					t.Fatal("unexpected probe or version")
				}
				return fields{"outcome": "healthy", "services": []any{}}, nil
			})
			if !ok || err != nil {
				t.Fatal(err)
			}
			if tc.after != "" {
				execQueue(t, q, tc.after)
			}
			if done, err := q.FinalizeReadiness(ctx); err != nil || !done {
				t.Fatal("recheck did not settle immediately", err)
			}
			eqQuery(t, q, tc.want, `SELECT outcome FROM deployment_observations WHERE task_id=2`)
			eqQuery(t, q, tc.want, `SELECT json_extract(result,'$.health_recheck.outcome') FROM tasks WHERE id=1`)
			eqQuery(t, q, "0", `SELECT count(*) FROM deployment_observations WHERE json_type(verification,'$.target.chart_version') IS NOT NULL OR json_type(verification,'$.legacy_helm_chart_version') IS NOT NULL`)
			if tc.want == "healthy" {
				eqQuery(t, q, "succeeded:timeout", `SELECT state||':'||json_extract(result,'$.initial_readiness_failure.outcome') FROM tasks WHERE id=1`)
				eqQuery(t, q, "success", `SELECT last_result FROM executor_status WHERE executor_id=1`)
			} else {
				eqQuery(t, q, "failed", `SELECT last_result FROM executor_status WHERE executor_id=1`)
				eqQuery(t, q, "needs_attention", `SELECT state FROM tasks WHERE id=2`)
			}
		})
	}
}
