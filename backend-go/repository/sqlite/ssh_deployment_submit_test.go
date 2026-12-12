package sqlite

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"maps"
	"testing"
)

// Released task/approval data, with a controlled adapter; not a remote deployment acceptance.
func testSSHSubmission(t *testing.T, source *Queue, dir string, c Claim, ev deployplan.Evidence, snapshot fields) {
	t.Helper()
	for _, mode := range []string{"submitted", "snapshot-failed", "marker-drift", "binding-drift", "approval-drift", "lease-lost", "ack-lost", "no-change", "missing-checkpoint", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			q, e := OpenQueue(t.Context(), cloneFetchSnapshot(t, source, dir))
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			q.now = source.now
			ctx := t.Context()
			if ok, e := q.ObserveReadiness(ctx, func(context.Context, fields, fields) (fields, error) { return fields{"outcome": "unhealthy"}, nil }); !ok || e != nil {
				t.Fatal("settle earlier fixture observation", ok, e)
			}
			if ok, e := q.FinalizeReadiness(ctx); !ok || e != nil {
				t.Fatal(ok, e)
			}
			if n, e := q.StartAttempt(ctx, c); n != 1 || e != nil {
				t.Fatal(n, e)
			}
			run, e := q.PrepareDeploymentRun(ctx, c, ev)
			if e != nil {
				t.Fatal(e)
			}
			calls, writes := 0, 0
			apply := func(ctx context.Context, m runtimeconn.Material, j *runtimeconn.Material, ref fields, owner runtimeconn.SSHProjectOwner, key []byte, bindings deployplan.BoundServices, markers map[string]string, point func(context.Context, deployplan.SSHDeploymentPoint) error) (deployplan.SSHDeploymentResult, error) {
				calls++
				var result deployplan.SSHDeploymentResult
				p := deployplan.SSHDeploymentPoint{Owner: owner, Evidence: ev, Snapshot: maps.Clone(snapshot), Baseline: fields{"kind": "ssh_compose", "fixture": true}}
				p.Snapshot["managed_markers"] = markers
				switch mode {
				case "snapshot-failed":
					execQueue(t, q, `CREATE TRIGGER reject_ssh_submit BEFORE INSERT ON executor_snapshots BEGIN SELECT RAISE(ABORT,'fixture'); END`)
				case "marker-drift":
					markers["releasetracker.io/deployment-id"] = "other"
				case "binding-drift":
					execQueue(t, q, `UPDATE executor_service_bindings SET service=service||'-changed' WHERE executor_id=json_extract((SELECT payload FROM tasks WHERE id=?),'$.executor_id')`, c.ID)
				case "approval-drift":
					changed := "changed"
					p.Evidence.DesiredHash = &changed
				case "lease-lost":
					execQueue(t, q, `UPDATE tasks SET owner='other-worker' WHERE id=?`, c.ID)
				case "no-change":
					p.NoChange = true
					p.Snapshot = nil
					result.Skipped = true
				case "missing-checkpoint":
					return result, nil
				}
				if e := point(ctx, p); e != nil {
					return result, e
				}
				if p.NoChange {
					return result, nil
				}
				writes++
				if mode == "duplicate" {
					if e := point(ctx, p); e == nil {
						t.Fatal("checkpoint replayed")
					}
				}
				if mode == "ack-lost" {
					return result, errors.New("fixture acknowledgement lost")
				}
				return result, nil
			}
			w, result, e := q.SubmitSSHDeployment(ctx, c, run, apply)
			written := mode == "submitted" || mode == "ack-lost" || mode == "duplicate"
			ok := mode == "submitted" || mode == "duplicate" || mode == "no-change"
			if (e == nil) != ok || (w.task == c.ID) != written || (writes == 1) != written || calls != 1 || result.Skipped != (mode == "no-change") {
				t.Fatal("submission boundary", mode, writes, calls, result.Skipped, e)
			}
			want := "0:0"
			if written {
				want = "1:1"
			}
			eqQuery(t, q, want, `SELECT json_extract(result,'$.mutation_started')||':'||(SELECT count(*) FROM executor_snapshots WHERE executor_run_id=?) FROM tasks WHERE id=?`, run, c.ID)
			if mode == "submitted" {
				testSSHReadinessSettlement(t, q, dir, w)
			}
			if written {
				if _, _, e = q.SubmitSSHDeployment(ctx, c, run, apply); e == nil || calls != 1 {
					t.Fatal("write reached adapter again", calls, e)
				}
				if _, e = q.RecoverExpired(ctx, true); e != nil {
					t.Fatal(e)
				}
				eqQuery(t, q, "needs_attention:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, c.ID)
				eqQuery(t, q, "1", `SELECT locked FROM executor_snapshots WHERE executor_run_id=?`, run)
			}
		})
	}
}
