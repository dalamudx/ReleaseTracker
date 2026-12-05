package sqlite

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReleasedSSHQueueReview(t *testing.T) {
	dir := os.Getenv("RT_WORKLOAD_DB")
	if dir == "" {
		t.Skip("requires released SSH queue")
	}
	var cases []struct {
		Task, Executor int64
		Identity       string
	}
	data, e := os.ReadFile(filepath.Join(dir, "ssh-queue.json"))
	if e != nil || json.Unmarshal(data, &cases) != nil || len(cases) != 2 {
		t.Fatal("missing SSH queue fixture")
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	for _, c := range cases {
		e = q.transaction(t.Context(), func(tx *sql.Tx) error {
			v, e := readExecutorSnapshot(t.Context(), tx, c.Executor, false, true)
			if e != nil {
				return e
			}
			var raw, scope string
			if e = tx.QueryRow(`SELECT payload,resource_key FROM tasks WHERE id=? AND kind='deploy'`, c.Task).Scan(&raw, &scope); e != nil {
				return e
			}
			p, e := materialJSON(&raw)
			if e != nil {
				return e
			}
			if v.Identity != c.Identity || v.Identity != p["config_identity"] || v.ResourceKey != scope {
				t.Fatal("released SSH identity or engine scope differs", v.Identity == c.Identity, v.ResourceKey == scope)
			}
			if _, e = storedDeploymentSnapshot(t.Context(), tx, c.Executor); e != errSnapshotUnsupported {
				t.Fatal("generic writer enabled for SSH", e)
			}
			req := EnqueueRequest{Kind: "deploy", TriggerMode: "manual", ResourceKey: scope, Payload: json.RawMessage(raw), JoinRunning: true}
			if e = tx.QueryRow(`SELECT target_label,dedupe_key FROM tasks WHERE id=?`, c.Task).Scan(&req.Label, &req.DedupeKey); e != nil {
				return e
			}
			n, e := enqueueTx(t.Context(), tx, req, time.Now())
			if e != nil || n != c.Task {
				t.Fatal("unchanged task not reused", e)
			}
			req.ResourceKey = "deployment-mutations"
			if _, e = enqueueTx(t.Context(), tx, req, time.Now()); e != errPayloadChanged {
				t.Fatal("lost engine scope reused a task", e)
			}
			req.ResourceKey = scope
			if _, e = tx.Exec(`UPDATE executors SET target_ref=json_set(target_ref,'$.working_dir','/another-project') WHERE id=?`, c.Executor); e != nil {
				return e
			}
			if _, e = enqueueTx(t.Context(), tx, req, time.Now()); e != errPayloadChanged {
				t.Fatal("moved project authorized by old task", e)
			}
			return nil
		})
		if e != nil {
			t.Fatal(e)
		}
	}
}
