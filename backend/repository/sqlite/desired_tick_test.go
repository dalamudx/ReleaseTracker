package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	now := time.Unix(2_000_000_000, 0)
	open := func() *Queue {
		q, e := OpenQueue(ctx, dir)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { q.Close() })
		return q
	}
	q := open()
	var oldA, oldB int64
	var oldPayload string
	if e := q.db.QueryRow(`SELECT min(id),max(id) FROM tasks WHERE kind='deploy'`).Scan(&oldA, &oldB); e != nil {
		t.Fatal(e)
	}
	if e := q.db.QueryRow(`SELECT payload FROM tasks WHERE id=?`, oldA).Scan(&oldPayload); e != nil {
		t.Fatal(e)
	}
	var old fields
	dec := json.NewDecoder(strings.NewReader(oldPayload))
	dec.UseNumber()
	if e := dec.Decode(&old); e != nil {
		t.Fatal(e)
	}
	rejectOld := func(q *Queue) {
		t.Helper()
		e := q.transaction(ctx, func(tx *sql.Tx) error { return verifyAutomaticTargets(ctx, tx, old) })
		if !errors.Is(e, errStaleDesired) {
			t.Fatal("stale first A request", e)
		}
	}
	rejectOld(q)
	t.Run("first A retry budget is not carried forward", func(t *testing.T) {
		copy, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, dir))
		if e != nil {
			t.Fatal(e)
		}
		defer copy.Close()
		execQueue(t, copy, `UPDATE tasks SET state='failed',result='{"mutation_started":false}',updated_at=? WHERE id=?`, epoch(now), oldA)
		id, e := copy.DispatchDesired(ctx, now)
		if e != nil || id <= oldB {
			t.Fatal(id, e)
		}
		var key string
		if e = copy.db.QueryRow(`SELECT trigger_key FROM task_triggers WHERE task_id=?`, id).Scan(&key); e != nil || !strings.HasSuffix(key, ":after:"+strconv.FormatInt(oldA, 10)) {
			t.Fatal(key, e)
		}
		execQueue(t, copy, `UPDATE tasks SET state='failed',result='{"mutation_started":false}',updated_at=? WHERE id=?`, epoch(now), id)
		if got, e := copy.DispatchDesired(ctx, now.Add(time.Minute)); e != nil || got != 0 {
			t.Fatal(got, e)
		}
		got, e := copy.DispatchDesired(ctx, now.Add(5*time.Minute))
		if e != nil || got <= id {
			t.Fatal(got, e)
		}
		eqQuery(t, copy, key+":retry1", `SELECT trigger_key FROM task_triggers WHERE task_id=?`, got)
	})
	t.Run("prior receipts pruned", func(t *testing.T) {
		copy, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, dir))
		if e != nil {
			t.Fatal(e)
		}
		defer copy.Close()
		execQueue(t, copy, `DELETE FROM task_triggers;DELETE FROM task_attempts;DELETE FROM tasks;UPDATE executor_desired_state SET last_completed_revision=desired_state_revision`)
		id, e := copy.DispatchDesired(ctx, now)
		if e != nil || id == 0 {
			t.Fatal(id, e)
		}
		if got, e := copy.DispatchDesired(ctx, now.Add(time.Minute)); e != nil || got != id {
			t.Fatal(got, e)
		}
		execQueue(t, copy, `UPDATE tasks SET state='succeeded' WHERE id=?`, id)
		if got, e := copy.DispatchDesired(ctx, now.Add(2*time.Minute)); e != nil || got != id {
			t.Fatal(got, e)
		}
		eqQuery(t, copy, "1", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
		eqQuery(t, copy, "0", `SELECT pending FROM executor_desired_state`)
	})
	execQueue(t, q, `CREATE TRIGGER fail_return BEFORE INSERT ON task_triggers BEGIN SELECT raise(ABORT,'test'); END`)
	if got, e := q.DispatchDesired(ctx, now); e == nil || got != 0 {
		t.Fatal(got, e)
	}
	eqQuery(t, q, "2", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
	eqQuery(t, q, "1", `SELECT count(*) FROM executor_desired_state WHERE pending AND json_type(desired_target,'$.desired_after_task_id') IS NULL`)
	execQueue(t, q, `DROP TRIGGER fail_return`)
	current, e := q.DispatchDesired(ctx, now)
	if e != nil || current <= oldB {
		t.Fatal(current, e)
	}
	eqQuery(t, q, "sha256:"+strings.Repeat("a", 64), `SELECT json_extract(payload,'$.targets[0].target[1]') FROM tasks WHERE id=? AND state='queued' AND attempts=0`, current)
	eqQuery(t, q, strconv.FormatInt(oldA, 10), `SELECT json_extract(payload,'$.desired_after_task_id') FROM tasks WHERE id=?`, current)
	eqQuery(t, q, "1", `SELECT count(*) FROM executor_desired_state WHERE pending AND last_completed_revision!=desired_state_revision AND desired_target_fingerprint=desired_target`)
	q.Close()
	q = open()
	now = now.Add(time.Minute)
	id, e := q.DispatchDesired(ctx, now)
	if e != nil || id != current {
		t.Fatal(id, e)
	}
	rejectOld(q)
	eqQuery(t, q, "3", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
	eqQuery(t, q, "1", `SELECT count(*) FROM task_triggers WHERE task_id=?`, current)
	execQueue(t, q, `UPDATE tasks SET state='no_change' WHERE id=?`, current)
	now = now.Add(time.Minute)
	if id, e = q.DispatchDesired(ctx, now); e != nil || id != current {
		t.Fatal(id, e)
	}
	eqQuery(t, q, "0", `SELECT pending FROM executor_desired_state`)
	eqQuery(t, q, "2", `SELECT count(*) FROM tasks WHERE state='succeeded' AND id IN (?,?)`, oldA, oldB)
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
