package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
	"maps"
	"strings"
	"testing"
)

// Database-only checkpoint test on a private copy. No remote mutation is dispatched.
func testSSHPoint(t *testing.T, q *Queue, c Claim, executor int64, ev deployplan.Evidence, payload fields) {
	t.Helper()
	ctx := t.Context()
	var point sshWritePoint
	point.payload = payload
	if e := q.transaction(ctx, func(tx *sql.Tx) error {
		var e error
		point.before, e = q.sshTaskInputs(ctx, tx, executor, c.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if n, e := q.StartAttempt(ctx, c); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	run, e := q.PrepareDeploymentRun(ctx, c, ev)
	if e != nil {
		t.Fatal(e)
	}
	base := json.RawMessage(`{"kind":"ssh_compose","fixture":true}`)
	// The exported fixture contains an earlier deployment still observing readiness. Complete it through the ordinary observer, not by deleting the fence.
	if _, e = q.checkpointDeploymentWrite(ctx, c, run, ev, base, nil, &point); e != errWriteBlocked {
		t.Fatal("pending observation must block SSH", e)
	}
	if ok, e := q.ObserveReadiness(ctx, func(context.Context, readiness.Object, readiness.Object) (readiness.Object, error) {
		return readiness.Object{"outcome": "unhealthy"}, nil
	}); !ok || e != nil {
		t.Fatal("unrelated fixture observation", ok, e)
	}
	if ok, e := q.FinalizeReadiness(ctx); !ok || e != nil {
		t.Fatal("unrelated fixture settlement", ok, e)
	}
	if _, e = q.CheckpointDeploymentWrite(ctx, c, run, ev, base); e == nil {
		t.Fatal("generic write accepted SSH")
	}
	for _, field := range []string{"lock_path", "lock_token", "connection_identity", "previous_images"} {
		bad := point
		bad.payload = maps.Clone(payload)
		bad.payload[field] = "wrong"
		if _, e = q.checkpointDeploymentWrite(ctx, c, run, ev, base, nil, &bad); e == nil {
			t.Fatal("accepted foreign snapshot", field)
		}
	}
	changes, ok := payload["changes"].([]any)
	if !ok || len(changes) != 1 {
		t.Fatal("expected one release change")
	}
	for _, k := range []string{"before", "after_sha256", "path"} {
		bad := point
		bad.payload = maps.Clone(payload)
		change := maps.Clone(changes[0].(fields))
		change[k] = "corrupt"
		bad.payload["changes"] = []any{change}
		if _, e = q.checkpointDeploymentWrite(ctx, c, run, ev, base, nil, &bad); e == nil {
			t.Fatal("corrupt file backup accepted", k)
		}
	}
	execQueue(t, q, `CREATE TRIGGER reject_ssh_point BEFORE INSERT ON executor_snapshots BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	if _, e = q.checkpointDeploymentWrite(ctx, c, run, ev, base, nil, &point); e == nil {
		t.Fatal("checkpoint survived missing snapshot")
	}
	eqQuery(t, q, "0", `SELECT json_extract(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_snapshots WHERE executor_run_id=?`, run)
	execQueue(t, q, `DROP TRIGGER reject_ssh_point`)
	if !provenResource.MatchString(c.ResourceKey) {
		t.Fatal("expected an engine-scoped SSH task")
	}
	peer := seedQueuedDeploy(t, q, c.ResourceKey, `{"executor_id":0}`, q.now())
	execQueue(t, q, `UPDATE tasks SET state='needs_attention',result='{"mutation_started":true}' WHERE id=?`, peer)
	for _, scope := range []string{c.ResourceKey, "deployment-mutations", "invalid"} {
		execQueue(t, q, `UPDATE tasks SET resource_key=? WHERE id=?`, scope, peer)
		if _, e = q.checkpointDeploymentWrite(ctx, c, run, ev, base, nil, &point); e != errWriteBlocked {
			t.Fatal("overlapping or unverified peer", e)
		}
	}
	other := "deployment-mutations:engine:" + strings.Repeat("f", 64)
	execQueue(t, q, `UPDATE tasks SET state='running',owner='other-worker',resource_key=?,payload=json_object('executor_id',?) WHERE id=?`, other, executor, peer)
	if _, e = q.checkpointDeploymentWrite(ctx, c, run, ev, base, nil, &point); e != errWriteBlocked {
		t.Fatal("same executor with a different scope", e)
	}
	execQueue(t, q, `UPDATE tasks SET payload='{"executor_id":0}' WHERE id=?`, peer)
	if _, e = q.checkpointDeploymentWrite(ctx, c, run, ev, base, nil, &point); e != nil {
		t.Fatal("owned SSH checkpoint", e)
	}
	var sid int64
	if e = q.db.QueryRow(`SELECT s.id FROM tasks t JOIN executor_snapshots s ON s.id=json_extract(t.result,'$.snapshot_id') WHERE t.id=? AND s.executor_run_id=? AND s.locked=1 AND json_extract(t.result,'$.mutation_started')=1`, c.ID, run).Scan(&sid); e != nil {
		t.Fatal(e)
	}
	saved, e := q.verifiedSnapshot(ctx, q.db.QueryRowContext, executor, sid, true)
	if e != nil || !sameBindingJSON(payload, saved) {
		t.Fatal("private snapshot readback", e)
	}
	if _, e = q.checkpointDeploymentWrite(ctx, c, run, ev, base, nil, &point); e == nil {
		t.Fatal("duplicate write authorized")
	}
}
