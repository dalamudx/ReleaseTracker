package sqlite

import (
	"bytes"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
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
	token := fixtureApproverSession(t, q)
	for _, trigger := range []string{"pre_rollback", "pre_update"} {
		var sid int64
		if err := q.db.QueryRow(`SELECT id FROM executor_snapshots WHERE trigger=?`, trigger).Scan(&sid); err != nil {
			t.Fatal(err)
		}
		var p recovery.Preview
		body := fields{"snapshot_id": sid, "include_diff": true, "recovery_scope": "workload_spec"}
		if err := json.Unmarshal(liveKubeRollbackHTTP(t, q, token, "/preview", body, 200), &p); err != nil || p.Diff == nil || p.Diff.Scope != "workload_spec" || p.Diff.Fingerprint == nil {
			t.Fatal("full spec preview", trigger, err)
		}
		request := fields{"snapshot_id": sid, "review_fingerprint": *p.Diff.Fingerprint}
		liveKubeRollbackHTTP(t, q, token, "", request, 409)
		request["recovery_scope"] = p.Diff.Scope
		var task recovery.Receipt
		if err := json.Unmarshal(liveKubeRollbackHTTP(t, q, token, "", request, 202), &task); err != nil {
			t.Fatal(err)
		}
		cl := take(t, q, "recover", 1, task.ID)
		if err := q.ExecuteClaimedKubeRecovery(ctx, *cl, rt.PrepareKubeRecovery(source.ManifestMembership(q.DiscoverySource, nil))); err != nil {
			t.Fatal("restore", trigger, err)
		}
		eqQuery(t, q, "succeeded", `SELECT state FROM tasks WHERE id=?`, task.ID)
	}
	t.Log("Restored manual, pre-rollback and pre-update snapshots; verified Ready Pods and rejected scope substitution")
}

func fixtureRecoveryPreview(t *testing.T, q *Queue, token string) (int64, string) {
	t.Helper()
	id := liveManualSnapshot(t, q, token)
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
	return liveSnapshotHTTP(t, q, token, "/rollback"+suffix, body, status)
}

func liveManualSnapshot(t *testing.T, q *Queue, token string) int64 {
	t.Helper()
	var result struct{ ID int64 }
	if e := json.Unmarshal(liveSnapshotHTTP(t, q, token, "/snapshots", fields{"note": "Before upgrade"}, 201), &result); e != nil || result.ID <= 0 {
		t.Fatal("manual snapshot", e)
	}
	return result.ID
}

func liveSnapshotHTTP(t *testing.T, q *Queue, token, suffix string, body fields, status int) []byte {
	t.Helper()
	router := gin.New()
	controller.RegisterSnapshotCapture(router, q)
	controller.RegisterKubeRollback(router, q, rt.ReadKubeRecovery)
	raw, e := json.Marshal(body)
	if e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("POST", "/api/executors/1"+suffix, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != status {
		t.Fatalf("live recovery HTTP: status %d, want %d: %s", res.Code, status, res.Body.String())
	}
	return res.Body.Bytes()
}
