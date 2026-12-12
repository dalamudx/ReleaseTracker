package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func replayDesired(t *testing.T, q *Queue, id int64, tracker string, want bool) {
	t.Helper()
	err := q.transaction(t.Context(), func(tx *sql.Tx) error {
		changed, err := publishExecutorDesired(t.Context(), tx, id, tracker, "2026-01-01T00:00:00")
		if err == nil && changed != want {
			t.Fatalf("tracker %q: changed=%t; want %t", tracker, changed, want)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func replayAutomaticRequest(t *testing.T, q *Queue, phase string) {
	t.Helper()
	req := EnqueueRequest{Kind: "deploy", TriggerMode: "automatic", JoinRunning: true, SupersedePending: true}
	var raw, key string
	var old int64
	if err := q.db.QueryRow(`SELECT t.id,t.target_label,t.resource_key,t.dedupe_key,t.payload,g.trigger_key FROM tasks t JOIN task_triggers g ON g.task_id=t.id WHERE t.kind='deploy'`).Scan(&old, &req.Label, &req.ResourceKey, &req.DedupeKey, &raw, &key); err != nil {
		t.Fatal(err)
	}
	req.TriggerKey = &key
	req.Payload = json.RawMessage(raw)
	now := time.Unix(100, 0)
	enqueue := func(wantErr bool) int64 {
		t.Helper()
		id, e := q.Enqueue(t.Context(), req, now)
		if wantErr && !errors.Is(e, errStaleDesired) || !wantErr && e != nil {
			t.Fatalf("enqueue: id=%d error=%v; want stale=%t", id, e, wantErr)
		}
		return id
	}
	if phase == "partial" {
		enqueue(true)
		eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE state='queued'`)
	} else if id := enqueue(false); id != old {
		t.Fatal("released duplicate did not join", id)
	}
	execQueue(t, q, `DELETE FROM task_triggers WHERE task_id=?`, old)
	execQueue(t, q, `DELETE FROM tasks WHERE id=?`, old)
	if phase == "partial" {
		enqueue(true)
		eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
		return
	}
	id := enqueue(false)
	if enqueue(false) != id {
		t.Fatal("duplicate request")
	}
	eqQuery(t, q, raw, `SELECT payload FROM tasks WHERE id=?`, id)
	eqQuery(t, q, "1", `SELECT count(*) FROM task_triggers WHERE task_id=?`, id)
	// A caller cannot send a stale authorization or smuggle extra services under the correct revision.
	var p fields
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		t.Fatal(err)
	}
	a := p["targets"].([]any)
	p["targets"] = append(a, a[0])
	req.Payload, _ = json.Marshal(p)
	enqueue(true)
	p["targets"] = a
	p["policy_bindings"] = p["policy_bindings"].([]any)[1:]
	req.Payload, _ = json.Marshal(p)
	enqueue(true)
	req.Payload = json.RawMessage(raw)
	execQueue(t, q, `UPDATE tasks SET payload=json_set(payload,'$.config_identity','old-config') WHERE id=?`, id)
	enqueue(true)
	execQueue(t, q, `UPDATE executor_desired_state SET pending=0`)
	enqueue(true)
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks`)
}
