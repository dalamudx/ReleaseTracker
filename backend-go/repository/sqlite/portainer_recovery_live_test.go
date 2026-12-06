package sqlite

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
)

// Export a confirmed task, not a live lease or an in-memory restore plan.
func queueStackRollback(t *testing.T, q *Queue, token, dbDir, work string) {
	t.Helper()
	var sid int64
	if err := q.db.QueryRow(`SELECT id FROM executor_snapshots WHERE executor_id=1 AND trigger='pre_update'`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	var preview recovery.Preview
	if err := json.Unmarshal(liveKubeRollbackHTTP(t, q, token, "/preview", fields{"snapshot_id": sid, "include_diff": true}, 200), &preview); err != nil || !preview.Valid || preview.Diff == nil || preview.Diff.Fingerprint == nil || len(preview.Diff.Lines) == 0 {
		t.Fatal("Stack recovery review unavailable", err, preview.Validation)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='recover'`)
	liveKubeRollbackHTTP(t, q, token, "", fields{"snapshot_id": sid, "review_fingerprint": strings.Repeat("0", 64)}, 409)
	request := fields{"snapshot_id": sid, "review_fingerprint": *preview.Diff.Fingerprint}
	execQueue(t, q, `DELETE FROM executor_service_bindings WHERE executor_id=1 AND service='worker'`)
	var partial recovery.Preview
	if err := json.Unmarshal(liveKubeRollbackHTTP(t, q, token, "/preview", fields{"snapshot_id": sid, "include_diff": true}, 200), &partial); err != nil || partial.Valid || partial.Diff != nil {
		t.Fatal("unbound worker was included in a recovery review", err)
	}
	liveKubeRollbackHTTP(t, q, token, "", request, 409)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='recover'`)
	execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'worker',10,'stable','now','now')`)
	for range 2 {
		liveKubeRollbackHTTP(t, q, token, "", request, 202)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE kind='recover' AND state='queued' AND attempts=0`)
	execQueue(t, q, `VACUUM INTO ?`, filepath.Join(work, "releases.db"))
	key, err := os.ReadFile(filepath.Join(dbDir, "system-secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(work, "system-secrets.json"), key, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestOwnedPortainerQueueRestore(t *testing.T) {
	work := os.Getenv("RT_PORTAINER_DIR")
	if work == "" {
		t.Skip("requires dedicated Portainer")
	}
	if os.Getenv("RT_RUN_REAL_PORTAINER_TESTS") != "1" || filepath.Dir(work) != "/data/temp" || !strings.HasPrefix(filepath.Base(work), "pi-task.") {
		t.Fatal("invalid fixture scope")
	}
	ctx := t.Context()
	q, err := OpenQueue(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	var id int64
	if err = q.db.QueryRow(`SELECT id FROM tasks WHERE kind='recover' AND state='queued'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	cl, err := q.Claim(ctx, "recover", 3*time.Minute, 1)
	if err != nil || cl == nil || cl.ID != id {
		t.Fatal("recovery not claimable", err)
	}
	if err = q.ExecuteClaimedKubeRecovery(ctx, *cl, rt.PrepareStackRecovery); err != nil {
		t.Fatal("Stack restore not verified", err)
	}
	eqQuery(t, q, "succeeded:1:succeeded", `SELECT state||':'||attempts||':'||json_extract(result,'$.recovery_outcome') FROM tasks WHERE id=?`, id)
	eqQuery(t, q, "1", `SELECT count(*) FROM executor_snapshots WHERE trigger='pre_rollback' AND json_extract(snapshot_data,'$.kind')='executor_encrypted_v1'`)
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_snapshot_claims`)
}
