package sqlite

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReleasedReturningRevision(t *testing.T) {
	base := os.Getenv("RT_BINDING_READBACK")
	if base == "" {
		t.Skip("requires released A/B/A fixture")
	}
	ctx := t.Context()
	dir := filepath.Join(base, "return-to-a")
	now := time.Now()
	for range 2 {
		q, e := OpenQueue(ctx, dir)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { q.Close() })
		id, e := q.DispatchDesired(ctx, now)
		if id != 0 || !errors.Is(e, errReturningDesired) {
			t.Fatal(id, e)
		}
		eqQuery(t, q, "1", `SELECT count(*) FROM executor_desired_state WHERE pending AND last_completed_revision!=desired_state_revision`)
		eqQuery(t, q, "2", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
		q.Close()
		now = now.Add(time.Minute)
	}
}
func exerciseDesiredTick(t *testing.T, original *Queue, path string, executor int64, rev string, now time.Time) {
	ctx := t.Context()
	dir := cloneFetchSnapshot(t, original, path)
	open := func() *Queue {
		q, e := OpenQueue(ctx, dir)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { q.Close() })
		return q
	}
	q := open()
	execQueue(t, q, `DELETE FROM task_triggers; DELETE FROM tasks; DELETE FROM executor_desired_state WHERE executor_id!=?`, executor)
	execQueue(t, q, `CREATE TRIGGER fail_dispatch BEFORE UPDATE OF next_eligible_at ON executor_desired_state BEGIN SELECT raise(ABORT,'test'); END`)
	if id, e := q.DispatchDesired(ctx, now); id != 0 || e == nil {
		t.Fatal(id, e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	execQueue(t, q, `DROP TRIGGER fail_dispatch`)
	execQueue(t, q, `UPDATE executors SET health_check=json_set(health_check,'$.strategy','manual_http') WHERE id=?`, executor)
	if got, e := q.DispatchDesired(ctx, now); got != 0 || !errors.Is(e, errSnapshotUnsupported) {
		t.Fatal("unsupported probe downgraded", got, e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "1", `SELECT pending FROM executor_desired_state WHERE executor_id=?`, executor)
	var saved string
	if e := original.db.QueryRow(`SELECT health_check FROM executors WHERE id=?`, executor).Scan(&saved); e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE executors SET health_check=? WHERE id=?`, saved, executor)
	now = now.Add(time.Minute)
	id, e := q.DispatchDesired(ctx, now)
	if id <= 0 || e != nil {
		t.Fatal(id, e)
	}
	if next, e := q.DispatchDesired(ctx, now); next != 0 || e != nil {
		t.Fatal(next, e)
	}
	q.Close()
	q = open()
	execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.readiness_timeout_seconds','777',?)`, fetchStamp(now))
	next, e := q.DispatchDesired(ctx, now.Add(30*time.Second))
	if next != id || e != nil {
		t.Fatal(next, e)
	}
	eqQuery(t, q, "600", `SELECT json_extract(payload,'$.health_check.readiness_timeout_seconds') FROM tasks WHERE id=?`, id)
	execQueue(t, q, `UPDATE tasks SET state='failed',attempts=1,result='{"mutation_started":false}',updated_at=? WHERE id=?`, epoch(now.Add(time.Minute)), id)
	q.Close()
	q = open()
	next, e = q.DispatchDesired(ctx, now.Add(time.Minute))
	if next != 0 || e != nil {
		t.Fatal(next, e)
	}
	eqQuery(t, q, fetchStamp(now.Add(6*time.Minute)), `SELECT next_eligible_at FROM executor_desired_state WHERE executor_id=?`, executor)
	next, e = q.DispatchDesired(ctx, now.Add(6*time.Minute))
	if next == 0 || next == id || e != nil {
		t.Fatal(next, e)
	}
	eqQuery(t, q, "777", `SELECT json_extract(payload,'$.health_check.readiness_timeout_seconds') FROM tasks WHERE id=?`, next)
	execQueue(t, q, `UPDATE tasks SET state='succeeded',result='{"mutation_started":true}',attempts=1 WHERE id=?`, next)
	q.Close()
	q = open()
	settled, e := q.DispatchDesired(ctx, now.Add(7*time.Minute))
	if settled != next || e != nil {
		t.Fatal(settled, e)
	}
	eqQuery(t, q, rev, `SELECT last_completed_revision FROM executor_desired_state WHERE NOT pending AND next_eligible_at IS NULL AND executor_id=?`, executor)
	eqQuery(t, q, "2", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
