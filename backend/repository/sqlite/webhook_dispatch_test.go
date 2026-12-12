package sqlite

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReleasedFetchDispatch(t *testing.T) {
	base := os.Getenv("RT_FETCH_DB")
	if base == "" {
		t.Skip("requires released webhook dispatcher snapshot")
	}
	ctx := t.Context()
	dir := filepath.Join(base, "dispatch")
	raw, e := os.ReadFile(filepath.Join(dir, "expected.json"))
	if e != nil {
		t.Fatal(e)
	}
	var want struct {
		ID      int64
		Payload string
		Dedupe  string `json:"dedupe_key"`
	}
	if e = json.Unmarshal(raw, &want); e != nil {
		t.Fatal(e)
	}
	open := func() *Queue {
		q, e := OpenQueue(ctx, dir)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { q.Close() })
		return q
	}
	q := open()
	q2 := open()
	now := time.Now()
	execQueue(t, q, `CREATE TRIGGER broken_link BEFORE UPDATE OF task_id ON source_refresh_requests WHEN new.task_id IS NOT NULL BEGIN SELECT raise(ABORT,'test'); END`)
	if id, e := q.DispatchWebhookFetch(ctx, now); e == nil || id != 0 {
		t.Fatal(id, e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE target_label='hook-check'`)
	eqQuery(t, q, "2", `SELECT count(*) FROM source_refresh_requests WHERE task_id IS NULL AND state='pending'`)
	execQueue(t, q, `DROP TRIGGER broken_link`)
	type receipt struct {
		id  int64
		err error
	}
	done := make(chan receipt, 2)
	for _, s := range []*Queue{q, q2} {
		go func() { id, e := s.DispatchWebhookFetch(ctx, now); done <- receipt{id, e} }()
	}
	first, second := <-done, <-done
	if first.err != nil || second.err != nil || min(first.id, second.id) != 0 || max(first.id, second.id) != want.ID {
		t.Fatal(first, second)
	}
	eqQuery(t, q, want.Payload, `SELECT payload FROM tasks WHERE id=?`, want.ID)
	eqQuery(t, q, want.Dedupe, `SELECT dedupe_key FROM tasks WHERE id=?`, want.ID)
	eqQuery(t, q, "1", `SELECT count(*) FROM task_triggers WHERE task_id=?`, want.ID)
	eqQuery(t, q, "2", `SELECT count(*) FROM source_refresh_requests WHERE task_id=? AND state='deferred'`, want.ID)
	q.Close()
	q2.Close()
	q = open()
	c := take(t, q, "fetch", 1, want.ID)
	if d, e := q.PrepareFetch(ctx, *c); e != nil || d != nil {
		t.Fatal(d, e)
	}
	if n, e := q.StartAttempt(ctx, *c); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	if ok, e := q.Finish(ctx, *c, Completion{State: "no_change"}); e != nil || !ok {
		t.Fatal(ok, e)
	}
	q.Close()
	q = open()
	for range 2 {
		if id, e := q.DispatchWebhookFetch(ctx, now); e != nil || id != 0 {
			t.Fatal(id, e)
		}
	}
	eqQuery(t, q, "2", `SELECT count(*) FROM source_refresh_requests WHERE task_id=? AND state='no_change' AND attempts=1 AND lease_until IS NULL`, want.ID)
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE target_label='hook-check'`)
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
