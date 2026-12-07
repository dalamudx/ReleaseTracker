package sqlite

import (
	"context"
	"testing"
	"time"
)

// Controlled native outcomes exercise persistence, not real container readiness.
func testSSHReadinessSettlement(t *testing.T, source *Queue, dir string, w DeploymentWrite) {
	t.Helper()
	for _, mode := range []string{"healthy", "unhealthy", "unknown", "snapshot-corrupt", "other-locked-snapshot", "foreign-run", "binding-drift", "handoff-failed", "finalize-failed"} {
		t.Run("readiness-"+mode, func(t *testing.T) {
			path := cloneFetchSnapshot(t, source, dir)
			q, e := OpenQueue(t.Context(), path)
			if e != nil {
				t.Fatal(e)
			}
			defer func() { q.Close() }()
			now := source.now()
			q.now = func() time.Time { return now }
			ctx := t.Context()
			if mode == "handoff-failed" {
				execQueue(t, q, `CREATE TRIGGER reject_handoff BEFORE INSERT ON deployment_observations BEGIN SELECT RAISE(ABORT,'fixture'); END`)
			}
			e = q.HandoffReadiness(ctx, w, Submission{Diagnostics: fields{"readiness_context": fields{"fixture": true}}})
			if mode == "handoff-failed" {
				if e == nil {
					t.Fatal("handoff fault ignored")
				}
				eqQuery(t, q, "0", `SELECT count(*) FROM deployment_observations WHERE task_id=?`, w.task)
				eqQuery(t, q, "1", `SELECT locked FROM executor_snapshots WHERE executor_run_id=?`, w.run)
				return
			}
			if e != nil {
				t.Fatal("handoff", e)
			}
			if e = q.Close(); e != nil {
				t.Fatal(e)
			}
			q, e = OpenQueue(ctx, path)
			if e != nil {
				t.Fatal(e)
			}
			q.now = func() time.Time { return now }
			if _, e = q.RecoverExpired(ctx, true); e != nil {
				t.Fatal(e)
			}
			eqQuery(t, q, "running:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, w.task)
			eqQuery(t, q, "1", `SELECT locked FROM executor_snapshots WHERE executor_run_id=?`, w.run)
			outcome := "healthy"
			if mode == "unhealthy" || mode == "unknown" {
				outcome = mode
			}
			for n := 0; n < 20; n++ {
				if ok, e := q.ObserveReadiness(ctx, func(context.Context, fields, fields) (fields, error) { return fields{"outcome": outcome}, nil }); !ok || e != nil {
					t.Fatal("observe", ok, e)
				}
				var state string
				var due float64
				if e = q.db.QueryRowContext(ctx, `SELECT state,due_at FROM deployment_observations WHERE task_id=?`, w.task).Scan(&state, &due); e != nil {
					t.Fatal(e)
				}
				if state == "finalizing" {
					break
				}
				if outcome == "unknown" {
					if e = q.db.QueryRowContext(ctx, `SELECT deadline FROM deployment_observations WHERE task_id=?`, w.task).Scan(&due); e != nil {
						t.Fatal(e)
					}
				}
				now = time.Unix(0, int64(due*1e9))
			}
			eqQuery(t, q, "finalizing", `SELECT state FROM deployment_observations WHERE task_id=?`, w.task)
			switch mode {
			case "other-locked-snapshot":
				execQueue(t, q, `INSERT INTO executor_snapshots(executor_id,locked,created_at,updated_at) VALUES(?,1,'fixture','fixture')`, w.executor)
				execQueue(t, q, `UPDATE deployment_observations SET finalization=json_set(finalization,'$.diagnostics.snapshot_id',(SELECT max(id) FROM executor_snapshots)) WHERE task_id=?`, w.task)
			case "snapshot-corrupt":
				execQueue(t, q, `UPDATE executor_snapshots SET snapshot_sha256=printf('%064d',0) WHERE executor_run_id=?`, w.run)
			case "foreign-run":
				execQueue(t, q, `UPDATE executor_snapshots SET executor_run_id=NULL WHERE executor_run_id=?`, w.run)
			case "binding-drift":
				execQueue(t, q, `UPDATE executor_service_bindings SET service=service||'-changed' WHERE executor_id=?`, w.executor)
			case "finalize-failed":
				execQueue(t, q, `CREATE TRIGGER reject_finalization BEFORE UPDATE OF status ON executor_run_history WHEN NEW.status='success' BEGIN SELECT RAISE(ABORT,'fixture'); END`)
			}
			ok, e := q.FinalizeReadiness(ctx)
			if mode == "snapshot-corrupt" || mode == "other-locked-snapshot" || mode == "foreign-run" || mode == "binding-drift" || mode == "finalize-failed" {
				if ok || e == nil {
					t.Fatal("unsafe finalization", ok, e)
				}
				eqQuery(t, q, "1", `SELECT locked FROM executor_snapshots WHERE id=json_extract((SELECT result FROM tasks WHERE id=?),'$.snapshot_id')`, w.task)
				eqQuery(t, q, "health_checking", `SELECT status FROM executor_run_history WHERE id=?`, w.run)
				if mode == "other-locked-snapshot" {
					eqQuery(t, q, "1", `SELECT locked FROM executor_snapshots WHERE id=(SELECT max(id) FROM executor_snapshots)`)
					eqQuery(t, q, "0", `SELECT count(*) FROM executor_notification_intents WHERE run_id=?`, w.run)
				}
				if mode != "finalize-failed" {
					return
				}
				execQueue(t, q, `DROP TRIGGER reject_finalization`)
				ok, e = q.FinalizeReadiness(ctx)
			}
			if !ok || e != nil {
				t.Fatal("finalize", ok, e)
			}
			want := "succeeded:0"
			if mode == "unhealthy" {
				want = "failed:1"
			}
			if mode == "unknown" {
				want = "needs_attention:1"
			}
			eqQuery(t, q, want, `SELECT t.state||':'||s.locked FROM tasks t JOIN executor_snapshots s ON s.id=json_extract(t.result,'$.snapshot_id') WHERE t.id=?`, w.task)
			if ok, e = q.FinalizeReadiness(ctx); ok || e != nil {
				t.Fatal("duplicate finalization", ok, e)
			}
			eqQuery(t, q, "1", `SELECT count(*) FROM executor_notification_intents WHERE run_id=?`, w.run)
		})
	}
}
