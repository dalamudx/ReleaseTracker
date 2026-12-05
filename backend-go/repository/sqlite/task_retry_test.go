package sqlite

import (
	"errors"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
)

func TestAdminFetchRetry(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	now := time.Now()
	q.now = func() time.Time { return now }
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'guard','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_rank,source_key,source_type,source_config,created_at,updated_at) VALUES(10,71,2,'a','github','{"repo":"org/a"}','now','now'),(11,71,1,'b','github','{"repo":"org/b"}','now','now');UPDATE settings SET value='2' WHERE key='system.fetch_retry_count'`)
	retries := 9
	failed, e := q.EnqueueFetch(t.Context(), FetchRequest{Tracker: "guard", Mode: "scheduled", SourceIDs: []int64{10}, PriorityAliases: []string{"v1"}, InitialAttempts: 4, MaxRetries: &retries}, now)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE tasks SET state='failed' WHERE id=?`, failed)
	if _, e = q.RetryFetchTask(t.Context(), "invalid", failed); e == nil {
		t.Fatal("invalid session accepted")
	}
	execQueue(t, q, `UPDATE settings SET value='78' WHERE key='system.admin_user_id'`)
	if _, e = q.RetryFetchTask(t.Context(), token, failed); e == nil {
		t.Fatal("non-admin accepted")
	}
	execQueue(t, q, `UPDATE settings SET value='77' WHERE key='system.admin_user_id'`)
	if _, e = q.RetryFetchTask(t.Context(), token, failed+99); !errors.Is(e, taskmgmt.ErrNotRetryable) {
		t.Fatal(e)
	}
	execQueue(t, q, `CREATE TRIGGER reject_retry_trigger BEFORE INSERT ON task_triggers BEGIN SELECT RAISE(ABORT,'fixture-private');END`)
	if r, e := q.RetryFetchTask(t.Context(), token, failed); e == nil || r.ID != 0 {
		t.Fatal("partial receipt", r, e)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "1", `SELECT count(*) FROM task_triggers`)
	execQueue(t, q, `DROP TRIGGER reject_retry_trigger`)
	type outcome struct {
		receipt taskmgmt.Receipt
		err     error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() { r, e := q.RetryFetchTask(t.Context(), token, failed); results <- outcome{r, e} }()
	}
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.receipt.ID != b.receipt.ID || a.receipt.ID == failed || a.receipt.State != "queued" || b.receipt.State != "queued" {
		t.Fatal(a, b)
	}
	eqQuery(t, q, "2", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "3", `SELECT count(*) FROM task_triggers`)
	eqQuery(t, q, "4|9|failed", `SELECT attempts||'|'||max_retries||'|'||state FROM tasks WHERE id=?`, failed)
	eqQuery(t, q, "0|2", `SELECT attempts||'|'||max_retries FROM tasks WHERE id=?`, a.receipt.ID)
	var raw []byte
	if e = q.db.QueryRow(`SELECT payload FROM tasks WHERE id=?`, a.receipt.ID).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	p, e := decodeFetch(raw)
	if e != nil || len(p.Sources) != 1 || p.Sources[0] != 10 || p.Mode != "manual" || len(p.Requests) != 0 || len(p.Priority) != 0 {
		t.Fatal(p, e)
	}
	claim, e := q.Claim(t.Context(), "fetch", time.Minute, 1)
	if e != nil || claim == nil || claim.ID != a.receipt.ID {
		t.Fatal(claim, e)
	}
	r, e := q.RetryFetchTask(t.Context(), token, failed)
	if e != nil || r.ID != claim.ID || r.State != "running" {
		t.Fatal("running task not reused", r, e)
	}
	eqQuery(t, q, "2", `SELECT count(*) FROM tasks`)
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config='{"repo":"org/new"}' WHERE id=10`)
	r, e = q.RetryFetchTask(t.Context(), token, failed)
	if e != nil || r.ID == claim.ID || r.State != "queued" {
		t.Fatal("configuration change reused old task", r, e)
	}
	execQueue(t, q, `DELETE FROM sessions`)
	if _, e = q.RetryFetchTask(t.Context(), token, failed); e == nil {
		t.Fatal("revoked session accepted")
	}
	eqQuery(t, q, "3", `SELECT count(*) FROM tasks`)
}
