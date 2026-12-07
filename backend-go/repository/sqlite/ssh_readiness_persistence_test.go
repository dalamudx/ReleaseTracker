package sqlite

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// The synthetic observation starts after acknowledged submission; this does not exercise a deployment write.
func TestSSHReadinessEnrollmentSurvivesRestart(t *testing.T) {
	q, _ := sshOwnerFixture(t)
	now := time.Unix(1000, 0).UTC()
	q.now = func() time.Time { return now }
	var raw string
	if e := q.db.QueryRow(`SELECT target_ref FROM executors WHERE id=20`).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	ref, e := materialJSON(&raw)
	if e != nil {
		t.Fatal(e)
	}
	config := fields{"id": 20, "runtime_connection_id": 50, "target_ref": ref, "service_bindings": []any{fields{"service": "selected", "tracker_source_id": 10, "channel_name": "stable"}}, "health_check": fields{"readiness_interval_seconds": 2, "readiness_stable_seconds": 0, "readiness_attempt_timeout_seconds": 5}}
	row := fields{"id": "new", "image_id": "digest", "image": "nginx:2", "state": fields{"Running": true}, "restart_count": 0}
	current := fields{"kind": "ssh_compose", "images": fields{"selected": "nginx:2"}, "containers": fields{"selected": []any{row}}}
	old := fields{"containers": fields{"selected": []any{fields{"id": "old"}}}}
	verification := fields{"baseline": old, "target": old, "readiness_context": fields{"targets": fields{"selected": "nginx:2"}, "expected": fields{"selected": "digest"}, "counts": fields{"selected": 1}}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	profile := config["health_check"].(fields)
	profile["strategy"], profile["tcp"] = "manual_tcp", fields{"host": "127.0.0.1", "port": listener.Addr().(*net.TCPAddr).Port}
	profile["attempt_timeout_seconds"], profile["probe_window_seconds"], profile["interval_seconds"] = 1, 5, 1
	conf, _ := json.Marshal(config)
	ver, _ := json.Marshal(verification)
	execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,payload,state,result,due_at,created_at,updated_at,max_retries,attempts) VALUES(100,'deploy','readiness:100','observer-fixture','observer','{"executor_id":20}','running','{"run_id":100,"mutation_complete":true}',1000,1000,1000,0,1);INSERT INTO executor_run_history(id,executor_id,status,started_at,created_at,diagnostics) VALUES(100,20,'health_checking','now','now','{}')`)
	execQueue(t, q, `INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at) VALUES(100,100,20,'*',?,?,'{}',1000,1100,1000)`, string(conf), string(ver))
	read := func(context.Context, runtimeconn.Material, *runtimeconn.Material, fields, runtimeconn.SSHProjectOwner, []string) (fields, error) {
		return current, nil
	}
	execQueue(t, q, `CREATE TRIGGER reject_ssh_enrollment BEFORE UPDATE OF diagnostics ON executor_run_history BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	if ok, e := q.ObserveReadiness(t.Context(), q.SSHDeploymentReadiness(read)); ok || e == nil {
		t.Fatal("enrollment must roll back", ok, e)
	}
	eqQuery(t, q, "old", `SELECT json_extract(verification,'$.target.containers.selected[0].id') FROM deployment_observations WHERE task_id=100`)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE json_extract(result,'$.health_check.outcome')='healthy'`)
	execQueue(t, q, `DROP TRIGGER reject_ssh_enrollment`)
	if ok, e := q.ObserveReadiness(t.Context(), q.SSHDeploymentReadiness(read)); !ok || e != nil {
		t.Fatal(ok, e)
	}
	eqQuery(t, q, "waiting:pending:new", `SELECT state||':'||outcome||':'||json_extract(verification,'$.target.containers.selected[0].id') FROM deployment_observations WHERE task_id=100`)
	var filename string
	if e := q.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&filename); e != nil {
		t.Fatal(e)
	}
	dir := filepath.Dir(filename)
	q.Close()
	reopened, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	reopened.now = func() time.Time { return now.Add(3 * time.Second) }
	if _, e = reopened.RecoverExpired(t.Context(), true); e != nil {
		t.Fatal(e)
	}
	if c, e := reopened.Claim(t.Context(), "deploy", time.Minute, 1); c != nil || e != nil {
		t.Fatal("observer redeployed", c, e)
	}
	if ok, e := reopened.ObserveReadiness(t.Context(), reopened.SSHDeploymentReadiness(read)); !ok || e != nil {
		t.Fatal(ok, e)
	}
	eqQuery(t, reopened, "finalizing:healthy", `SELECT state||':'||outcome FROM deployment_observations WHERE task_id=100`)
	eqQuery(t, reopened, "manual_tcp:probe_passed", `SELECT json_extract(value,'$.method')||':'||json_extract(value,'$.message') FROM deployment_observations,json_each(result,'$.services') WHERE task_id=100 AND json_extract(value,'$.service')='Application probe'`)
	eqQuery(t, reopened, "healthy", `SELECT json_extract(result,'$.health_check.outcome') FROM tasks WHERE id=100`)
	eqQuery(t, reopened, "1:1", `SELECT count(*)||':'||max(attempts) FROM tasks`)
}
