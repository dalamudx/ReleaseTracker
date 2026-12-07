package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
)

// Reopen the approved fixture DB after the independent Portainer proxy writer has returned a container ID.
func TestOwnedReadScopedReplica(t *testing.T) {
	dir := os.Getenv("RT_PORTAINER_DIR")
	if dir == "" {
		t.Skip("requires dedicated Portainer")
	}
	if os.Getenv("RT_RUN_REAL_PORTAINER_TESTS") != "1" || filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") {
		t.Fatal("invalid test scope")
	}
	ctx := context.Background()
	q, err := OpenQueue(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if os.Getenv("RT_STACK_MULTI_REPLICA_PROBE") == "1" {
		var id int64
		if err = q.db.QueryRow(`SELECT id FROM tasks WHERE kind='deploy' AND json_type(result,'$.stack_replica_intent.members')='array'`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("RT_STACK_MULTI_RECEIPT_FAIL") == "1" {
			if _, err = q.RecoverExpired(ctx, true); err != nil {
				t.Fatal(err)
			}
			eqQuery(t, q, "needs_attention:1:1", `SELECT state||':'||attempts||':'||json_array_length(payload,'$.stack_submission.candidate_ids') FROM tasks WHERE id=?`, id)
		} else {
			settleOwnedReplica(t, q, id)
			confirmOwnedReplicaRollback(t, q, dir, id)
		}
		if next, e := q.Claim(ctx, "deploy", time.Minute, 1); e != nil || next != nil {
			t.Fatal("replayed after restart", e)
		}
		return
	}

	candidate, err := os.ReadFile(filepath.Join(dir, "candidate-id"))
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	var saved string
	if err := q.db.QueryRow(`SELECT id,json_extract(result,'$.stack_replica_intent') FROM tasks WHERE kind='deploy' AND json_type(result,'$.stack_replica_intent')='object'`).Scan(&id, &saved); err != nil {
		t.Fatal(err)
	}
	intent, err := materialJSON(&saved)
	if err != nil {
		t.Fatal(err)
	}
	var in serviceTaskInputs
	var owner map[string]string
	err = q.transaction(ctx, func(tx *sql.Tx) (e error) {
		in.Executor, e = storedExecutorSnapshot(ctx, tx, 1, true)
		if e != nil {
			return e
		}
		in.Material, e = q.runtimeMaterial(ctx, tx.QueryRowContext, in.Executor.Executor["runtime_connection_id"].(int64))
		if e != nil {
			return e
		}
		owner, e = stackOwner(ctx, tx, id)
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	base := str(in.Material.Config["base_url"])
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatal("not the dedicated endpoint")
	}
	read := func(i fields, cid string, markers map[string]string) (fields, error) {
		return rt.ReadStackReplicaReplacement(ctx, in.Material, in.Executor.Executor["target_ref"].(fields), i, []byte(q.jwtSecret), cid, markers)
	}
	row, err := read(intent, string(candidate), owner)
	if err != nil || row["id"] != string(candidate) || row["image"] != intent["approved_image"] || row["image_id"] == intent["previous_image_id"] || row["state"].(fields)["Running"] != true {
		t.Fatal("did not verify replacement", err)
	}
	for _, k := range []string{"peer_hash", "stack_hash", "engine_id", "replica", "declared_image", "approved_image"} {
		bad := maps.Clone(intent)
		bad[k] = "stale"
		if v, e := read(bad, string(candidate), owner); e == nil || v != nil {
			t.Fatalf("accepted changed %s", k)
		}
	}
	if v, e := read(intent, str(intent["previous_container_id"]), owner); e == nil || v != nil {
		t.Fatal("accepted old member")
	}
	if v, e := read(intent, string(candidate), nil); e == nil || v != nil {
		t.Fatal("accepted missing owner")
	}
	settleOwnedReplica(t, q, id)
	confirmOwnedReplicaRollback(t, q, dir, id)
}

func confirmOwnedReplicaRollback(t *testing.T, q *Queue, dir string, id int64) {
	t.Helper()
	var err error
	var sid int64
	if err = q.db.QueryRow(`SELECT json_extract(result,'$.snapshot_id') FROM tasks WHERE id=?`, id).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	token, err := os.ReadFile(filepath.Join(dir, "review-session"))
	if err != nil {
		t.Fatal(err)
	}
	var preview recovery.Preview
	if err = json.Unmarshal(liveKubeRollbackHTTP(t, q, string(token), "/preview", fields{"snapshot_id": sid, "include_diff": true}, 200), &preview); err != nil || !preview.Valid || preview.Diff == nil || preview.Diff.Fingerprint == nil || len(preview.Diff.Lines) == 0 {
		if preview.Validation != nil {
			t.Fatal("no scoped recovery fingerprint:", *preview.Validation)
		}
		t.Fatal("no scoped recovery fingerprint", err, preview.Validation)
	}
	rq := fields{"snapshot_id": sid, "review_fingerprint": *preview.Diff.Fingerprint}
	execQueue(t, q, `UPDATE executor_service_bindings SET service='worker' WHERE executor_id=1 AND service='api'`)
	liveKubeRollbackHTTP(t, q, string(token), "", rq, 409)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='recover'`)
	execQueue(t, q, `UPDATE executor_service_bindings SET service='api' WHERE executor_id=1 AND service='worker'`)
	liveKubeRollbackHTTP(t, q, string(token), "", fields{"snapshot_id": sid, "review_fingerprint": strings.Repeat("0", 64)}, 409)
	for range 2 {
		liveKubeRollbackHTTP(t, q, string(token), "", rq, 202)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE kind='recover' AND state='queued' AND attempts=0`)
}

func settleOwnedReplica(t *testing.T, q *Queue, id int64) {
	t.Helper()
	ctx := t.Context()
	for range 100 {
		if _, e := q.ObserveReadiness(ctx, q.StackReplicaDeploymentReadiness(rt.ReadStackReplicaReplacements)); e != nil {
			t.Fatal(e)
		}
		done, e := q.FinalizeReadiness(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if done {
			break
		}
		time.Sleep(time.Second)
	}
	eqQuery(t, q, "succeeded:1:healthy", `SELECT state||':'||attempts||':'||json_extract(result,'$.health_check.outcome') FROM tasks WHERE id=?`, id)
}
