package sqlite

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"testing"
)

type recoveryFault struct {
	comparison   recovery.Comparison
	base         fields
	submit       func() error
	beforePermit func()
}

func (f recoveryFault) Comparison() recovery.Comparison { return f.comparison }
func (f recoveryFault) Baseline() fields                { return f.base }
func (f recoveryFault) Submit(ctx context.Context, permit func(context.Context) error) error {
	if f.beforePermit != nil {
		f.beforePermit()
	}
	if e := permit(ctx); e != nil {
		return e
	}
	return f.submit()
}
func (f recoveryFault) Verify(context.Context, fields) (bool, error) { return true, nil }
func (f recoveryFault) Close() error                                 { return nil }
func checkRecoveryWriteBoundaries(t *testing.T, parent *Queue, dir string, c Claim, read recovery.Read) {
	t.Helper()
	for _, mode := range []string{"before-marker", "last-gate", "lost-ack", "crash-after-marker", "finish-rollback", "success"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			q, e := OpenQueue(ctx, cloneFetchSnapshot(t, parent, dir))
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			// The shared released fixture contains an unrelated active readiness handoff. Settle only that synthetic handoff in the independent fault-injection copy.
			execQueue(t, q, `UPDATE deployment_observations SET state='completed' WHERE state='waiting'; UPDATE tasks SET state='succeeded',owner=NULL,lease_until=NULL WHERE id IN (SELECT task_id FROM deployment_observations WHERE state='completed'); UPDATE executor_run_history SET status='success',finished_at='2026-01-01' WHERE id IN (SELECT run_id FROM deployment_observations WHERE state='completed')`)
			if mode == "before-marker" {
				execQueue(t, q, `CREATE TRIGGER reject_safety BEFORE INSERT ON executor_snapshots BEGIN SELECT RAISE(ABORT,'fixture');END`)
			}
			writes := 0
			prepare := func(ctx context.Context, m runtimeconn.Material, ref, snap fields) (recovery.Prepared, error) {
				comp, e := read(ctx, m, ref, snap)
				return recoveryFault{comparison: comp, base: snap, beforePermit: func() {
					if mode == "last-gate" {
						execQueue(t, q, `UPDATE executors SET description='edited after checkpoint' WHERE id=(SELECT json_extract(payload,'$.executor_id') FROM tasks WHERE id=?)`, c.ID)
					}
				}, submit: func() error {
					writes++
					eqQuery(t, q, "1:1", `SELECT json_extract(result,'$.mutation_started')||':'||attempts FROM tasks WHERE id=?`, c.ID)
					switch mode {
					case "lost-ack":
						return errors.New("lost ack")
					case "crash-after-marker":
						cancel()
						return ctx.Err()
					case "finish-rollback":
						execQueue(t, q, `CREATE TRIGGER fail_release BEFORE DELETE ON executor_snapshot_claims BEGIN SELECT RAISE(ABORT,'fixture');END`)
					}
					return nil
				}}, e
			}
			e = q.ExecuteClaimedKubeRecovery(ctx, c, prepare)
			if (e == nil) != (mode == "success") {
				t.Fatal("unexpected recovery result", e)
			}
			if mode == "before-marker" {
				eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, c.ID)
				if writes != 0 {
					t.Fatal("wrote without safety snapshot")
				}
				return
			}
			if mode == "last-gate" {
				if writes != 0 {
					t.Fatal("stale approval reached remote")
				}
				eqQuery(t, q, "needs_attention", `SELECT state FROM tasks WHERE id=?`, c.ID)
				return
			}
			if writes != 1 {
				t.Fatal("incorrect number of writes", writes)
			}
			switch mode {
			case "crash-after-marker", "finish-rollback":
				eqQuery(t, q, "running", `SELECT state FROM tasks WHERE id=?`, c.ID)
				eqQuery(t, q, "1", `SELECT count(*) FROM executor_snapshot_claims`)
				if mode == "finish-rollback" {
					execQueue(t, q, `DROP TRIGGER fail_release`)
				}
				if _, e = q.RecoverExpired(t.Context(), true); e != nil {
					t.Fatal(e)
				}
				fallthrough
			case "lost-ack":
				eqQuery(t, q, "needs_attention", `SELECT state FROM tasks WHERE id=?`, c.ID)
			case "success":
				eqQuery(t, q, "succeeded", `SELECT state FROM tasks WHERE id=?`, c.ID)
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM executor_snapshot_claims`)
			eqQuery(t, q, "1", `SELECT count(*) FROM executor_snapshots WHERE trigger='pre_rollback'`)
			if e = q.ExecuteClaimedKubeRecovery(t.Context(), c, prepare); e == nil || writes != 1 {
				t.Fatal("replayed an uncertain or completed recovery", e)
			}
		})
	}
}
