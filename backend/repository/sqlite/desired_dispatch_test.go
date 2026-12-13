package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestManualAndAutomaticAdmission(t *testing.T) {
	for _, first := range []string{"manual", "automatic", "both queued"} {
		t.Run(first, func(t *testing.T) {
			q, token, _ := runExecutorFixture(t)
			ctx := t.Context()
			now := time.Now()
			q.now = func() time.Time { return now }
			execQueue(t, q, `UPDATE executors SET update_mode='immediate'`)
			replayDesired(t, q, 1, "edge", true)
			if first != "manual" {
				id, err := q.DispatchDesired(ctx, now)
				if err != nil || id == 0 {
					t.Fatal(id, err)
				}
				if err = q.AdmissionReadFailed(ctx, *take(t, q, "deploy", 1, id), errors.New("offline")); err != nil {
					t.Fatal(err)
				}
			}
			manual, err := q.RunExecutor(ctx, token, 1)
			if err != nil {
				t.Fatal(err)
			}
			if first == "both queued" {
				execQueue(t, q, `UPDATE tasks SET state='queued',error_code='admission_evidence_unavailable' WHERE error_code='manual_deployment_pending'`)
				eqQuery(t, q, "2", `SELECT count(*) FROM tasks WHERE state='queued'`)
			}
			now = now.Add(time.Minute)
			if id, err := q.DispatchDesired(ctx, now); id != 0 || err != nil {
				t.Fatal("duplicate dispatch", id, err)
			}
			eqQuery(t, q, "1:1", `SELECT count(*)||':'||sum(json_extract(payload,'$.manual')) FROM tasks WHERE state='queued'`)
			eqQuery(t, q, "1", `SELECT count(*) FROM task_triggers WHERE task_id=? AND trigger_mode='manual'`, manual.ID)
			if ok, err := q.Cancel(ctx, manual.ID, now); !ok || err != nil {
				t.Fatal(ok, err)
			}
			now = now.Add(time.Minute)
			id, err := q.DispatchDesired(ctx, now)
			if id == 0 || id == manual.ID || err != nil {
				t.Fatal("pending desired state lost", id, err)
			}
			eqQuery(t, q, "automatic", `SELECT trigger_mode FROM task_triggers WHERE task_id=?`, id)
		})
	}
}

func TestManualPreservesDistinctAndProtectedAutomaticTasks(t *testing.T) {
	for _, change := range []string{
		`payload=json_set(payload,'$.targets[0].target[1]','sha256:other')`,
		`payload=json_set(payload,'$.policy_bindings[0].service','other')`,
		`run_now_requested_at=1,run_now_requested_by='admin'`,
		`approval_pending=1`,
		`error_code='maintenance_window'`,
	} {
		t.Run(change, func(t *testing.T) {
			q, token, _ := runExecutorFixture(t)
			execQueue(t, q, `UPDATE executors SET update_mode='immediate'`)
			replayDesired(t, q, 1, "edge", true)
			id, err := q.DispatchDesired(t.Context(), q.now())
			if id == 0 || err != nil {
				t.Fatal(id, err)
			}
			execQueue(t, q, `UPDATE tasks SET `+change+` WHERE id=?`, id)
			if _, err = q.RunExecutor(t.Context(), token, 1); err != nil {
				t.Fatal(err)
			}
			eqQuery(t, q, "queued", `SELECT state FROM tasks WHERE id=?`, id)
		})
	}
}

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
			id, e = q.enqueueDesired(ctx, tx, executor, revision, s, now)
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
