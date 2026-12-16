package sqlite

import (
	"testing"
	"time"
)

func TestDeploymentSettlement(t *testing.T) {
	for _, mode := range []string{"before-write", "ambiguous", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			q, _ := newTestQueue(t)
			ctx := t.Context()
			execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'c','kubernetes','{}','2026-01-01','2026-01-01');
				INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'ex','kubernetes',1,'tr',1,'immediate','{"mode":"kubernetes_workload"}','2026-01-01','2026-01-01');
				INSERT INTO executor_run_history(id,executor_id,status,started_at,created_at) VALUES(42,1,'queued','2026-01-01T00:00:00','2026-01-01');
				INSERT INTO executor_status(executor_id,last_result,last_version,updated_at) VALUES(1,'success','v1','2026-01-01')`)
			id := seedQueuedDeploy(t, q, "deployment-mutations", `{"executor_id":1}`, time.Now())
			c := take(t, q, "deploy", 1, id)
			if _, err := q.StartAttempt(ctx, *c); err != nil {
				t.Fatal(err)
			}
			started := "true"
			state, status := "failed", "failed"
			switch mode {
			case "before-write":
				started = "false"
			case "ambiguous":
				state = "needs_attention"
			case "disabled":
				state, status = "succeeded", "success"
			}
			execQueue(t, q, `UPDATE tasks SET result=json_object('run_id',42,'mutation_started',json(?)) WHERE id=?`, started, id)
			settle := func() error {
				if mode == "disabled" {
					w := DeploymentWrite{task: id, owner: c.Owner, run: 42, executor: 1, resourceKey: "deployment-mutations", config: `{"name":"ex","health_check":{"readiness_enabled":false,"notify_result":true}}`}
					return q.HandoffReadiness(ctx, w, Submission{ToVersion: point("v2")})
				}
				return q.FinishDeploymentRun(ctx, *c, 42, state, "deploy_failed", "")
			}
			execQueue(t, q, `CREATE TRIGGER fail_notice BEFORE INSERT ON executor_notification_intents BEGIN SELECT RAISE(ABORT,'test'); END`)
			if err := settle(); err == nil {
				t.Fatal("ignored intent failure")
			}
			eqQuery(t, q, "running:queued:success", `SELECT t.state||':'||r.status||':'||s.last_result FROM tasks t,executor_run_history r,executor_status s`)
			execQueue(t, q, `DROP TRIGGER fail_notice`)
			if err := settle(); err != nil {
				t.Fatal(err)
			}
			if err := settle(); err == nil {
				t.Fatal("accepted stale settlement")
			}
			eqQuery(t, q, state+":"+started, `SELECT t.state||':'||json_type(t.result,'$.mutation_started') FROM tasks t JOIN task_attempts a ON a.task_id=t.id WHERE t.result=a.result AND t.state=a.state AND a.finished_at IS NOT NULL AND json_extract(t.result,'$.run_id')=42`)
			eqQuery(t, q, status+":not_performed", `SELECT i.final_result FROM executor_notification_intents i JOIN executor_run_history r ON r.id=i.run_id JOIN executor_status s ON s.executor_id=r.executor_id WHERE r.status=s.last_result AND r.status=? AND i.notify_health_result=0 AND json_extract(i.payload,'$.health_check.performed')=0`, status)
			eqQuery(t, q, "0", `SELECT count(*) FROM deployment_observations`)
			if mode == "disabled" {
				eqQuery(t, q, "pending:v2", `SELECT json_extract(result,'$.baseline_status')||':'||last_version FROM tasks,executor_status WHERE json_type(result,'$.mutation_complete')='true'`)
			} else {
				eqQuery(t, q, "deploy_failed:v1", `SELECT last_error||':'||last_version FROM executor_status`)
			}
		})
	}
}
