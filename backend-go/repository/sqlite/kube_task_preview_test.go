package sqlite

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"testing"
)

func testKubeQueueEvidence(t *testing.T, q *Queue, executor, task int64) {
	t.Helper()
	ctx := t.Context()
	calls := 0
	read := func(_ context.Context, m runtimeconn.Material, ref fields, key []byte, b deployplan.BoundServices) (deployplan.Evidence, error) {
		calls++
		if m.Kind != "kubernetes" || ref["mode"] != "kubernetes_workload" || len(key) == 0 || len(b) != 2 {
			t.Fatal("missing persisted input")
		}
		for _, v := range b {
			if v.Tag == "" || v.Digest == "" {
				t.Fatal("missing selected coordinate")
			}
		}
		return deployplan.Evidence{Runtime: "captured"}, nil
	}
	v, e := q.ReviewKubeDeploymentTask(ctx, executor, task, read)
	if e != nil || v.Runtime != "captured" || calls != 1 {
		t.Fatal("released task evidence", e, calls)
	}
	for _, change := range []struct{ apply, undo string }{
		{`UPDATE executor_service_bindings SET service='changed-'||service WHERE executor_id=?`, `UPDATE executor_service_bindings SET service=substr(service,9) WHERE executor_id=?`},
		{`UPDATE executors SET enabled=0 WHERE id=?`, `UPDATE executors SET enabled=1 WHERE id=?`},
	} {
		v, e := q.ReviewKubeDeploymentTask(ctx, executor, task, func(ctx context.Context, m runtimeconn.Material, ref fields, key []byte, b deployplan.BoundServices) (deployplan.Evidence, error) {
			v, e := read(ctx, m, ref, key, b)
			execQueue(t, q, change.apply, executor)
			return v, e
		})
		execQueue(t, q, change.undo, executor)
		if e == nil || v.Runtime != "" {
			t.Fatal("changed input returned evidence")
		}
	}
	failure := errors.New("fixture-read-failed")
	v, e = q.ReviewKubeDeploymentTask(ctx, executor, task, func(context.Context, runtimeconn.Material, fields, []byte, deployplan.BoundServices) (deployplan.Evidence, error) {
		return deployplan.Evidence{Runtime: "partial"}, failure
	})
	if !errors.Is(e, failure) || v.Runtime != "" {
		t.Fatal("failed read returned evidence")
	}
	execQueue(t, q, `UPDATE executor_service_bindings SET service='changed-'||service WHERE executor_id=?`, executor)
	before := calls
	_, e = q.ReviewKubeDeploymentTask(ctx, executor, task, read)
	execQueue(t, q, `UPDATE executor_service_bindings SET service=substr(service,9) WHERE executor_id=?`, executor)
	if e == nil || calls != before {
		t.Fatal("invalid binding reached runtime")
	}
	var state string
	var attempts int
	if e = q.db.QueryRow(`SELECT state,attempts FROM tasks WHERE id=?`, task).Scan(&state, &attempts); e != nil || state != "queued" || attempts != 0 {
		t.Fatal("preview mutated task", e, state, attempts)
	}
}
