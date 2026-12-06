package sqlite

import (
	"context"
	"database/sql"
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
	for range 100 {
		if _, err = q.ObserveReadiness(ctx, q.StackReplicaDeploymentReadiness(rt.ReadStackReplicaReplacement)); err != nil {
			t.Fatal(err)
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
