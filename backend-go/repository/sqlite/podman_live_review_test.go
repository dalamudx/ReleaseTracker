package sqlite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
)

func TestPodmanLiveRecoveryReview(t *testing.T) {
	q, root, _ := mutationFixture(t, "RT_PODMAN_REVIEW_DB")
	router, _ := managementSPARouter(q)
	controller.RegisterSnapshotReads(router, q)
	controller.RegisterKubeRollback(router, q, runtimeprobe.ReadKubeRecovery)
	runManagementSPA(t, root, router, "podman-review")
	b, err := os.ReadFile(filepath.Join(root, "review.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		ID   int64
		Diff recovery.Diff
	}
	if err = json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	auth, err := os.ReadFile(filepath.Join(root, "access"))
	if err != nil {
		t.Fatal(err)
	}
	read := runtimeprobe.ReadKubeRecovery
	p, err := q.PreviewKubeSnapshot(t.Context(), string(auth), 4, &want.ID, true, read)
	if err != nil || !p.Valid || p.Diff == nil || p.Diff.Fingerprint == nil || want.Diff.Fingerprint == nil || *p.Diff.Fingerprint != *want.Diff.Fingerprint || p.Diff.Scope != want.Diff.Scope || len(p.Diff.Lines) != len(want.Diff.Lines) {
		t.Fatal("native preview differs from released review", err)
	}
	for i, line := range p.Diff.Lines {
		released := want.Diff.Lines[i]
		if line.Path != released.Path || line.Operation != released.Operation || (line != released && !line.Redacted) {
			t.Fatal("unexpected public diff")
		}
	}
	out, _ := json.Marshal(p)
	if strings.Contains(string(out), "private-") {
		t.Fatal("exposed private environment")
	}
	execQueue(t, q, `UPDATE podman_target_lineages SET members=json_set(members,'$[0].container_id',?) WHERE executor_id=4`, strings.Repeat("f", 64))
	p, err = q.PreviewKubeSnapshot(t.Context(), string(auth), 4, &want.ID, true, read)
	if err != nil || p.Valid || p.Diff != nil {
		t.Fatal("same name authorized unrecorded member", err)
	}
	execQueue(t, q, `UPDATE podman_target_lineages SET members=json_set(members,'$[0].container_id',(SELECT json_extract(target_ref,'$.container_id') FROM executors WHERE id=4)) WHERE executor_id=4`)
	p, err = q.PreviewKubeSnapshot(t.Context(), string(auth), 4, &want.ID, true, func(ctx context.Context, m runtimeconn.Material, ref, snap fields) (recovery.Comparison, error) {
		c, e := read(ctx, m, ref, snap)
		if e == nil {
			execQueue(t, q, `UPDATE podman_target_lineages SET generation=generation+1 WHERE executor_id=4`)
		}
		return c, e
	})
	if err != recovery.ErrReview || p.Diff != nil {
		t.Fatal("generation change returned stale evidence", err)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
}
