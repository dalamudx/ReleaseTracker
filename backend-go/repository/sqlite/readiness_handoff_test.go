package sqlite

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func checkReadinessHandoff(t *testing.T, parent *Queue, dir string, w DeploymentWrite, now time.Time) {
	t.Helper()
	ctx := t.Context()
	cp := cloneFetchSnapshot(t, parent, dir)
	q, e := OpenQueue(ctx, cp)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	q.now = func() time.Time { return now }
	execQueue(t, q, `UPDATE executors SET name='later edit' WHERE id=1; INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.readiness_pull_grace_seconds','42','now')`)
	bad := w
	bad.owner = "lost"
	if e = q.HandoffReadiness(ctx, bad, Submission{}); !errors.Is(e, errLeaseLost) {
		t.Fatal(e)
	}
	bad = w
	bad.run++
	if e = q.HandoffReadiness(ctx, bad, Submission{}); !errors.Is(e, errLeaseLost) {
		t.Fatal(e)
	}
	execQueue(t, q, `CREATE TRIGGER reject_readiness BEFORE UPDATE OF owner ON tasks WHEN NEW.owner IS NULL BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	if e = q.HandoffReadiness(ctx, w, Submission{}); e == nil {
		t.Fatal("missing rollback")
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM deployment_observations`)
	eqQuery(t, q, "queued", `SELECT status FROM executor_run_history WHERE id=?`, w.run)
	execQueue(t, q, `DROP TRIGGER reject_readiness`)
	if e = q.HandoffReadiness(ctx, w, Submission{}); e != nil {
		t.Fatal(e)
	}
	if e = q.HandoffReadiness(ctx, w, Submission{}); !errors.Is(e, errLeaseLost) {
		t.Fatal("duplicate handoff", e)
	}
	eqQuery(t, q, "demo:fixture-before:42:1:600.0", `SELECT json_extract(executor_config,'$.name')||':'||json_extract(verification,'$.baseline.target')||':'||json_extract(verification,'$.pull_grace_seconds')||':'||json_extract(verification,'$.target.capture_error')||':'||(deadline-started_at) FROM deployment_observations WHERE task_id=?`, w.task)
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE id=? AND state='running' AND owner IS NULL AND json_type(result,'$.mutation_complete')='true' AND json_extract(result,'$.health_check.outcome')='pending'`, w.task)
	t.Run("post-deployment monitoring", func(t *testing.T) { checkRuntimeWatch(t, q, cp, w, now) })
	if dst := os.Getenv("RT_HANDOFF_EXPORT"); dst != "" {
		execQueue(t, q, `VACUUM INTO ?`, filepath.Join(dst, "releases.db"))
		b, e := os.ReadFile(filepath.Join(cp, "system-secrets.json"))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dst, "system-secrets.json"), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	q.Close()
	q2, e := OpenQueue(ctx, cp)
	if e != nil {
		t.Fatal(e)
	}
	defer q2.Close()
	if _, e = q2.RecoverExpired(ctx, true); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q2, "health_checking", `SELECT status FROM executor_run_history WHERE id=?`, w.run)
	eqQuery(t, q2, "waiting", `SELECT state FROM deployment_observations WHERE task_id=?`, w.task)
	if c, e := q2.Claim(ctx, "deploy", time.Minute, 1); c != nil || e != nil {
		t.Fatal("readiness replay", e)
	}
	q2.now = func() time.Time { return now.Add(time.Second) }
	entered, release := make(chan struct{}), make(chan struct{})
	old := make(chan error, 1)
	go func() {
		saved, e := q2.ObserveReadiness(ctx, func(context.Context, readiness.Object, readiness.Object) (readiness.Object, error) {
			close(entered)
			<-release
			return readiness.Object{"outcome": "unhealthy"}, nil
		})
		if saved && e == nil {
			e = errors.New("stale sample replaced newer probe")
		}
		old <- e
	}()
	<-entered
	saved, e := q2.ObserveReadiness(ctx, func(context.Context, readiness.Object, readiness.Object) (readiness.Object, error) {
		return readiness.Object{"outcome": "pending", "services": []any{}}, nil
	})
	close(release)
	older := <-old
	if e != nil || older != nil || !saved {
		t.Fatal("concurrent observation", e, older, saved)
	}
	eqQuery(t, q2, "pending", `SELECT outcome FROM deployment_observations WHERE task_id=?`, w.task)
	eqQuery(t, q2, "pending", `SELECT json_extract(result,'$.health_check.outcome') FROM tasks WHERE id=?`, w.task)
}
