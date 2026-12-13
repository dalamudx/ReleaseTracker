package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
)

func TestApproveDeploymentPlan(t *testing.T) {
	t.Parallel()
	for _, label := range []string{"fresh", "legacy", "expired", "repeat", "wrong-fingerprint", "wrong-plan", "changed", "unavailable", "missing-reader", "missing-task", "missing-plan", "deleted", "revoked", "revoked-during-read", "deleted-during-read", "config-changed", "plan-changed", "cancelled", "late-failure", "foreign-owner"} {
		t.Run(label, func(t *testing.T) {
			q, c, ev := stageFixture(t)
			execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(1,'fixture',1,'now','now'); INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(1,1,'image','container','now','now'); UPDATE executors SET tracker_source_id=1,channel_name='stable',target_ref='{"mode":"container","container_name":"fixture"}' WHERE id=1`)
			if label != "legacy" {
				ev.ConfigurationDiff = fields{"changes": []any{}}
			}
			p, e := q.StageDeployment(t.Context(), c, ev)
			if e != nil {
				t.Fatal(e)
			}
			token := fixtureApprover(t, q)
			q.now = func() time.Time { return time.Unix(103, 0) }
			in := taskmgmt.PlanApproval{PlanID: p.ID, Fingerprint: p.Fingerprint}
			calls, wantCalls := 0, 1
			var want error
			switch label {
			case "legacy":
				wantCalls = 0
			case "wrong-fingerprint":
				in.Fingerprint = "old"
				want = taskmgmt.ErrPlanChanged
				wantCalls = 0
			case "wrong-plan":
				in.PlanID++
				want = taskmgmt.ErrPlanChanged
				wantCalls = 0
			case "expired":
				execQueue(t, q, `UPDATE deployment_plans SET expires_at=100`)
			case "changed", "plan-changed", "foreign-owner":
				want = taskmgmt.ErrPlanChanged
			case "unavailable", "config-changed":
				want = taskmgmt.ErrPlanEvidence
			case "missing-reader":
				want = taskmgmt.ErrPlanEvidence
				wantCalls = 0
			case "missing-task":
				c.ID = 404
				want = taskmgmt.ErrMissing
				wantCalls = 0
			case "missing-plan":
				execQueue(t, q, `DELETE FROM deployment_admission_events; DELETE FROM deployment_plans`)
				want = taskmgmt.ErrApprovalStale
				wantCalls = 0
			case "deleted":
				execQueue(t, q, `DELETE FROM executors WHERE id=1`)
				want = taskmgmt.ErrExecutorDeleted
				wantCalls = 0
			case "deleted-during-read":
				want = taskmgmt.ErrExecutorDeleted
			case "revoked":
				execQueue(t, q, `DELETE FROM sessions`)
				want = identity.ErrRevoked
				wantCalls = 0
			case "revoked-during-read":
				want = identity.ErrRevoked
			case "cancelled":
				execQueue(t, q, `UPDATE tasks SET state='cancelled',approval_pending=0`)
				want = taskmgmt.ErrNotAwaitingApproval
				wantCalls = 0
			}
			read := func(_ context.Context, executor, task int64) (deployplan.Evidence, error) {
				calls++
				if executor != 1 || task != 100 {
					t.Fatal(executor, task)
				}
				switch label {
				case "changed":
					ev.Configuration = fields{"current_image": "nginx:0.9.0"}
				case "unavailable":
					return deployplan.Evidence{}, errors.New("private-runtime-token")
				case "revoked-during-read":
					execQueue(t, q, `DELETE FROM sessions`)
				case "deleted-during-read":
					execQueue(t, q, `DELETE FROM executors WHERE id=1`)
				case "config-changed":
					execQueue(t, q, `UPDATE executors SET channel_name='other'`)
				case "plan-changed":
					execQueue(t, q, `UPDATE deployment_plans SET fingerprint='newer'`)
				case "late-failure":
					execQueue(t, q, `CREATE TRIGGER fail_approval BEFORE UPDATE ON tasks WHEN NEW.approval_pending=0 BEGIN SELECT RAISE(ABORT,'private-runtime-token'); END`)
				case "foreign-owner":
					ev.Markers = []fields{{"releasetracker.io/managed-by": "other"}}
				}
				return ev, nil
			}
			if label == "missing-reader" {
				read = nil
			}
			out, e := q.ApproveDeploymentPlan(t.Context(), token, c.ID, in, read)
			if label == "late-failure" {
				if e == nil {
					t.Fatal("late failure accepted")
				}
			} else if !errors.Is(e, want) {
				t.Fatalf("got %v want %v", e, want)
			}
			if calls != wantCalls {
				t.Fatal(calls, wantCalls)
			}
			if e == nil {
				if out.TaskID != 100 || out.Status != "queued" {
					t.Fatal(out)
				}
				eqQuery(t, q, "approved:fixture-admin", `SELECT state||':'||approved_by FROM deployment_plans WHERE id=?`, out.PlanID)
				eqQuery(t, q, "queued:0", `SELECT state||':'||approval_pending FROM tasks WHERE id=100`)
				eqQuery(t, q, "1", `SELECT count(*) FROM managed_targets`)
				if label == "expired" && out.PlanID == p.ID {
					t.Fatal("expired plan reused")
				}
				if label == "repeat" {
					q.now = func() time.Time { return time.Unix(104, 0) }
					again, err := q.ApproveDeploymentPlan(t.Context(), token, c.ID, in, read)
					if err != nil || again != out || calls != 1 {
						t.Fatal(again, err, calls)
					}
					eqQuery(t, q, "103:1903", `SELECT cast(approved_at AS INT)||':'||cast(expires_at AS INT) FROM deployment_plans WHERE id=?`, out.PlanID)
				}
			}
			if label == "changed" {
				eqQuery(t, q, "2", `SELECT count(*) FROM deployment_plans`)
				eqQuery(t, q, "pending", `SELECT state FROM deployment_plans ORDER BY id DESC LIMIT 1`)
			}
			if label == "late-failure" {
				eqQuery(t, q, "1902", `SELECT expires_at FROM deployment_plans WHERE id=?`, p.ID)
				eqQuery(t, q, "0", `SELECT count(*) FROM managed_targets`)
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
			eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=100`)
		})
	}
}
