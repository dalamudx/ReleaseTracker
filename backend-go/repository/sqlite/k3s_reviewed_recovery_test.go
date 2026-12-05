package sqlite

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/fernet/fernet-go"
	"testing"
)

// Seed an image-only snapshot from the actual pre-update immutable Pod-template reference; this fixture does not claim to capture an application or volume snapshot.
func fixtureRecoveryPreview(t *testing.T, q *Queue, token string, before rt.Workload) (int64, string) {
	t.Helper()
	ref := before.Ref
	image := before.Containers[0].Image
	snap := fields{"mode": "kubernetes_workload", "runtime_type": "kubernetes", "kind": ref.Kind, "namespace": ref.Namespace, "name": ref.Name, "workload": fields{"metadata": fields{"uid": before.UID}}, "containers": fields{"web": image}, "recovery_scope": "container_images"}
	raw, e := legacyjson.SnapshotBytes(snap)
	if e != nil {
		t.Fatal(e)
	}
	encrypted, e := fernet.EncryptAndSign(raw, q.key)
	if e != nil {
		t.Fatal(e)
	}
	env, _ := json.Marshal(fields{"kind": "executor_encrypted_v1", "secret": string(encrypted)})
	r, e := q.db.Exec(`INSERT INTO executor_snapshots(executor_id,snapshot_data,trigger,image_at_capture,snapshot_format_version,snapshot_sha256,snapshot_size_bytes,created_at,updated_at) VALUES(1,?,'pre_update',?,1,?,?, '2026-01-01','2026-01-01')`, string(env), image, fmt.Sprintf("%x", sha256.Sum256(raw)), len(raw))
	if e != nil {
		t.Fatal(e)
	}
	id, e := r.LastInsertId()
	if e != nil {
		t.Fatal(e)
	}
	p, e := q.PreviewKubeRollback(t.Context(), token, 1, id, rt.ReadKubeRecovery)
	if e != nil || p.Diff == nil || p.Diff.Fingerprint == nil {
		t.Fatal("initial K3s recovery preview", e)
	}
	return id, *p.Diff.Fingerprint
}
func checkLiveRecoveryRefresh(t *testing.T, q *Queue, token string, id int64, old string, sent rt.Workload) {
	t.Helper()
	ctx := t.Context()
	if _, e := q.SubmitKubeRollback(ctx, token, 1, id, old, rt.ReadKubeRecovery); !errors.Is(e, recovery.ErrReview) {
		t.Fatal("old K3s review survived", e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='recover'`)
	p, e := q.PreviewKubeRollback(ctx, token, 1, id, rt.ReadKubeRecovery)
	if e != nil || p.Diff == nil || p.Diff.Fingerprint == nil || *p.Diff.Fingerprint == old {
		t.Fatal("refreshed K3s review", e)
	}
	fresh := *p.Diff.Fingerprint
	r, e := q.SubmitKubeRollback(ctx, token, 1, id, fresh, rt.ReadKubeRecovery)
	if e != nil {
		t.Fatal(e)
	}
	c := take(t, q, "recover", 1, r.ID)
	if e = q.VerifyClaimedKubeRollback(ctx, *c, rt.ReadKubeRecovery); e != nil {
		t.Fatal(e)
	}
	m, e := q.RuntimeMaterial(ctx, 1)
	if e != nil {
		t.Fatal(e)
	}
	k, e := rt.NewKubernetes(m)
	if e != nil {
		t.Fatal(e)
	}
	defer k.Close()
	after, e := k.Workload(ctx, sent.Ref)
	if e != nil || after.UID != sent.UID || after.Generation != sent.Generation || after.Containers[0] != sent.Containers[0] {
		t.Fatal("recovery admission changed the workload", e)
	}
	t.Log("K3s recovery: old confirmation refused; refreshed snapshot accepted and rechecked after claim; no recovery PATCH")
}
