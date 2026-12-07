package sqlite

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"testing"
)

func testBoundContainerTask(t *testing.T, q *Queue, executor, task int64) {
	t.Helper()
	ctx := t.Context()
	calls := 0
	read := func(_ context.Context, m runtimeconn.Material, ref fields, key []byte, b deployplan.BoundServices) (deployplan.Evidence, error) {
		calls++
		v, ok := b[""]
		if !ok || len(b) != 1 || len(v.Proofs) != 0 || v.SourceImage != "scope/app11" || v.Digest != "sha256:000000000000000000000000000000000000000000000000000000000000009f" || v.Tag != "1.0" || ref["mode"] != "container" || m.Kind != "docker" || len(key) == 0 {
			t.Fatal("wrong single-container queue selection")
		}
		return deployplan.Evidence{Runtime: "fixture"}, nil
	}
	ev, err := q.ReviewContainerDeploymentTask(ctx, executor, task, "docker", read)
	if err != nil || ev.Runtime != "fixture" || calls != 1 {
		t.Fatal("bound task not reviewed", err, calls)
	}
	ev, err = q.ReviewContainerDeploymentTask(ctx, executor, task, "docker", func(c context.Context, m runtimeconn.Material, r fields, k []byte, b deployplan.BoundServices) (deployplan.Evidence, error) {
		ev, e := read(c, m, r, k, b)
		execQueue(t, q, `UPDATE tasks SET state='cancelled' WHERE id=?`, task)
		return ev, e
	})
	if err == nil || ev.Runtime != "" || calls != 2 {
		t.Fatal("stale task evidence returned", err, calls)
	}
}
