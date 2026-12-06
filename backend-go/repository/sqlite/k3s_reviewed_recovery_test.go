package sqlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/source"
	"github.com/fernet/fernet-go"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

func TestIsolatedK3sRollback(t *testing.T) {
	if os.Getenv("RT_K3S_PHASE") != "claimed-rollback" {
		t.Skip("requires isolated rollback fixture")
	}
	dir := os.Getenv("RT_K3S_DIR")
	ns := os.Getenv("RT_K3S_NS")
	if os.Getenv("RT_RUN_K3S_ACCEPTANCE") != "1" || filepath.Dir(dir) != "/data/temp" || !regexp.MustCompile(`^rt-go-check-[0-9a-f]{24}$`).MatchString(ns) {
		t.Fatal("invalid fixture scope")
	}
	ctx := t.Context()
	q, e := OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	var id int64
	if e = q.db.QueryRow(`SELECT id FROM tasks WHERE kind='recover' AND state='queued'`).Scan(&id); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q, ns, `SELECT json_extract(target_ref,'$.namespace') FROM executors WHERE id=1`)
	eqQuery(t, q, "fixture", `SELECT json_extract(target_ref,'$.name') FROM executors WHERE id=1`)
	cl, e := q.Claim(ctx, "recover", 3*time.Minute, 1)
	if e != nil || cl == nil || cl.ID != id {
		t.Fatal("recovery not claimable", e)
	}
	if e = q.ExecuteClaimedKubeRecovery(ctx, *cl, rt.PrepareKubeRecovery(source.ManifestMembership(q.DiscoverySource, nil))); e != nil {
		t.Fatal("rollback not verified", e)
	}
	eqQuery(t, q, "succeeded:succeeded:1", `SELECT state||':'||json_extract(result,'$.recovery_outcome')||':'||attempts FROM tasks WHERE id=?`, id)
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_snapshot_claims`)
	eqQuery(t, q, "1", `SELECT count(*) FROM executor_snapshots WHERE trigger='pre_rollback' AND json_extract(snapshot_data,'$.kind')='executor_encrypted_v1'`)
	t.Log("Restored original snapshot via claimed recovery task and verified owned Ready Pod manifest; encrypted pre-rollback snapshot retained")
}

// Seed an image-only snapshot from the actual pre-update immutable Pod-template reference; this fixture does not claim to capture an application or volume snapshot.
func fixtureRecoveryPreview(t *testing.T, q *Queue, token string, before rt.Workload) (int64, string) {
	t.Helper()
	ref := before.Ref
	image := before.Containers[0].Image
	snap := fields{"mode": "kubernetes_workload", "runtime_type": "kubernetes", "kind": ref.Kind, "namespace": ref.Namespace, "name": ref.Name, "workload": fields{"metadata": fields{"uid": before.UID}}, "containers": fields{"web": image}, "recovery_scope": "container_images"}
	if ref.Kind != "Deployment" {
		m, e := q.RuntimeMaterial(t.Context(), 1)
		if e != nil {
			t.Fatal(e)
		}
		operation, e := rt.PrepareKubeRecovery(nil)(t.Context(), m, fields{"kind": ref.Kind, "namespace": ref.Namespace, "name": ref.Name}, snap)
		if e != nil {
			t.Fatal(e)
		}
		snap = operation.Baseline()
		operation.Close()
		if snap["recovery_scope"] != "workload_spec" {
			t.Fatal("expected full API spec")
		}
	}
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
	var p recovery.Preview
	if e := json.Unmarshal(liveKubeRollbackHTTP(t, q, token, "/preview", fields{"snapshot_id": id, "include_diff": true}, 200), &p); e != nil || p.Diff == nil || p.Diff.Fingerprint == nil {
		t.Fatal("initial K3s recovery preview", e)
	}
	return id, *p.Diff.Fingerprint
}
func checkLiveRecoveryRefresh(t *testing.T, q *Queue, token string, id int64, old string, sent rt.Workload, dbDir, dir string) {
	t.Helper()
	liveKubeRollbackHTTP(t, q, token, "", fields{"snapshot_id": id, "review_fingerprint": old}, 409)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='recover'`)
	var p recovery.Preview
	if e := json.Unmarshal(liveKubeRollbackHTTP(t, q, token, "/preview", fields{"snapshot_id": id, "include_diff": true}, 200), &p); e != nil || p.Diff == nil || p.Diff.Fingerprint == nil || *p.Diff.Fingerprint == old {
		t.Fatal("refreshed K3s review", e)
	}
	fresh := *p.Diff.Fingerprint
	var r, repeated recovery.Receipt
	request := fields{"snapshot_id": id, "review_fingerprint": fresh}
	if e := json.Unmarshal(liveKubeRollbackHTTP(t, q, token, "", request, 202), &r); e != nil {
		t.Fatal(e)
	}
	if e := json.Unmarshal(liveKubeRollbackHTTP(t, q, token, "", request, 202), &repeated); e != nil || r.ID != repeated.ID {
		t.Fatal("duplicate recovery task", e)
	}
	eqQuery(t, q, "queued:0", `SELECT state||':'||attempts FROM tasks WHERE id=?`, r.ID)
	// Pass only a queued, reviewed task to the next process, never a live lease or an in-memory operation.
	execQueue(t, q, `VACUUM INTO ?`, filepath.Join(dir, "releases.db"))
	b, e := os.ReadFile(filepath.Join(dbDir, "system-secrets.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "system-secrets.json"), b, 0600); e != nil {
		t.Fatal(e)
	}
	t.Logf("K3s recovery: snapshot %d, task %d queued after refreshing the review; workload UID=%s generation=%d", id, r.ID, sent.UID, sent.Generation)
}

func liveKubeRollbackHTTP(t *testing.T, q *Queue, token, suffix string, body fields, status int) []byte {
	t.Helper()
	router := gin.New()
	controller.RegisterKubeRollback(router, q, rt.ReadKubeRecovery)
	raw, e := json.Marshal(body)
	if e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("POST", "/api/executors/1/rollback"+suffix, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != status {
		t.Fatalf("live recovery HTTP: status %d, want %d: %s", res.Code, status, res.Body.String())
	}
	return res.Body.Bytes()
}
