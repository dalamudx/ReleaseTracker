package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"
)

type dispatchFixture struct {
	Inputs struct {
		Identity string
		Scope    string `json:"resource_key"`
		Health   fields
	}
	Request struct {
		Kind, Payload string
		Key           string `json:"trigger_key"`
		Scope         string `json:"resource_key"`
		Dedupe        string `json:"dedupe_key"`
		Label         string `json:"target_label"`
		Mode          string `json:"trigger_mode"`
	}
}

func checkReleasedHandoff(t *testing.T, original *Queue, path string, executor int64, revision, phase string, f dispatchFixture) {
	t.Helper()
	dir := cloneFetchSnapshot(t, original, path)
	ctx := t.Context()
	open := func() *Queue {
		q, e := OpenQueue(ctx, dir)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { q.Close() })
		return q
	}
	q := open()
	execQueue(t, q, `DELETE FROM task_triggers;DELETE FROM tasks`)
	wantSnapshot := deploymentSnapshot{Identity: f.Inputs.Identity, ResourceKey: f.Inputs.Scope, Health: f.Inputs.Health}
	now := time.Unix(200, 0)
	run := func(q *Queue) (id int64, e error) {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			s, e := storedDeploymentSnapshot(ctx, tx, executor)
			if e != nil {
				return e
			}
			if s.Identity != wantSnapshot.Identity || s.ResourceKey != wantSnapshot.ResourceKey || !sameBindingJSON(s.Health, wantSnapshot.Health) {
				return fmt.Errorf("snapshot mismatch for %s: identity matches=%t, scope matches=%t, health matches=%t", phase, s.Identity == wantSnapshot.Identity, s.ResourceKey == wantSnapshot.ResourceKey, sameBindingJSON(s.Health, wantSnapshot.Health))
			}
			id, e = enqueueDesired(ctx, tx, executor, revision, s, now)
			return e
		})
		return
	}
	if phase == "partial" {
		if id, e := run(q); id != 0 || !errors.Is(e, errStaleDesired) {
			t.Fatal(id, e)
		}
		eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
		return
	}
	q2 := open()
	type answer struct {
		id int64
		e  error
	}
	results := make(chan answer, 2)
	for _, store := range []*Queue{q, q2} {
		go func() { id, e := run(store); results <- answer{id, e} }()
	}
	a, b := <-results, <-results
	if a.e != nil || b.e != nil || a.id <= 0 || a.id != b.id {
		t.Fatalf("dispatch: (%d,%v) (%d,%v)", a.id, a.e, b.id, b.e)
	}
	want := f.Request
	eqQuery(t, q, want.Payload, `SELECT payload FROM tasks WHERE id=? AND kind=? AND target_label=? AND resource_key=? AND dedupe_key=? AND attempts=0 AND max_retries=0`, a.id, want.Kind, want.Label, want.Scope, want.Dedupe)
	eqQuery(t, q, want.Key, `SELECT trigger_key FROM task_triggers WHERE task_id=? AND trigger_mode=?`, a.id, want.Mode)
	eqQuery(t, q, "1", `SELECT count(*) FROM task_triggers`)
	q.Close()
	q = open()
	if id, e := run(q); id != a.id || e != nil {
		t.Fatal(id, e)
	}
	if phase == "single" {
		exerciseDesiredTick(t, q, dir, executor, revision, now)
	}
	if phase != "only-c" {
		return
	}
	id := a.id
	for i := 1; i <= 2; i++ {
		execQueue(t, q, `UPDATE tasks SET state='failed',attempts=1,result='{"mutation_started":false}',updated_at=? WHERE id=?`, epoch(now), id)
		if got, e := run(q); got != 0 {
			t.Fatal("retried early", got)
		} else {
			var wait *desiredRetryDue
			if !errors.As(e, &wait) {
				t.Fatal(e)
			}
			now = wait.at
		}
		next, e := run(q)
		if e != nil || next == id {
			t.Fatal(next, e)
		}
		eqQuery(t, q, fmt.Sprintf("%s:retry%d", want.Key, i), `SELECT trigger_key FROM task_triggers WHERE task_id=?`, next)
		id = next
	}
	execQueue(t, q, `UPDATE tasks SET state='failed',attempts=1,result=NULL WHERE id=?`, id)
	if got, e := run(q); e != nil || got != id {
		t.Fatal("uncertain write replay", got, e)
	}
	execQueue(t, q, `UPDATE tasks SET result='{"mutation_started":false}' WHERE id=?`, id)
	if got, e := run(q); got != 0 || !errors.Is(e, errDesiredRetryLimit) {
		t.Fatal(got, e)
	}
	eqQuery(t, q, "3", `SELECT count(*) FROM tasks`)
}
