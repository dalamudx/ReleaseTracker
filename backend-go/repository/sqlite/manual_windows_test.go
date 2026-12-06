package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

func TestManualWindowWriteBoundary(t *testing.T) {
	for _, mode := range []string{"manual", "maintenance_window", "immediate"} {
		t.Run(mode, func(t *testing.T) {
			q, token, _ := runExecutorFixture(t)
			window := `{"start_time":"23:00","end_time":"02:00","timezone":"Asia/Shanghai","days_of_week":[0]}`
			execQueue(t, q, `UPDATE executors SET update_mode=?,maintenance_window=?`, mode, window)
			receipt, e := q.RunExecutor(t.Context(), token, 1)
			if e != nil {
				t.Fatal(e)
			}
			if e = q.transaction(t.Context(), func(tx *sql.Tx) error {
				_, err := storedDeploymentSnapshot(t.Context(), tx, 1)
				if !errors.Is(err, errSnapshotUnsupported) {
					t.Fatalf("automatic admission was expanded: %v", err)
				}
				return nil
			}); e != nil {
				t.Fatal(e)
			}
			c := take(t, q, "deploy", 1, receipt.ID)
			raw := string(c.Payload)
			p, e := materialJSON(&raw)
			if e != nil {
				t.Fatal(e)
			}
			ev := deployplan.Evidence{Runtime: "offline", Target: "nginx-fixture", Recovery: "container_config", Configuration: fields{"current_image": "nginx:0.9"}}
			review, e := deployplan.ReviewTask(c.ID, p, ev)
			if e != nil {
				t.Fatal(e)
			}
			execQueue(t, q, `INSERT INTO managed_targets(target_id,executor_id,identity_key,created_at,updated_at) VALUES('fixture',1,?,0,0)`, review.IdentityKey)
			execQueue(t, q, `INSERT INTO deployment_plans(task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_by,approved_at) VALUES(?,1,'fixture',?,?,?,'{}','approved','fixture',0,?,'fixture-admin',1)`, c.ID, review.Fingerprint, review.IdentityKey, review.EvidenceHash, epoch(q.now())+3600)
			if _, e = q.StartAttempt(t.Context(), *c); e != nil {
				t.Fatal(e)
			}
			run, e := q.PrepareDeploymentRun(t.Context(), *c, ev)
			if e != nil {
				t.Fatal(e)
			}
			baseline := json.RawMessage(`{"target":"fixture-before"}`)
			execQueue(t, q, `UPDATE executors SET maintenance_window=json_set(maintenance_window,'$.end_time','03:00')`)
			if _, e = q.CheckpointDeploymentWrite(t.Context(), *c, run, ev, baseline); !errors.Is(e, errPayloadChanged) {
				t.Fatal("changed window used old authorization", e)
			}
			eqQuery(t, q, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
			execQueue(t, q, `UPDATE executors SET maintenance_window=?`, window)
			if _, e = q.CheckpointDeploymentWrite(t.Context(), *c, run, ev, baseline); e != nil {
				t.Fatal(e)
			}
			eqQuery(t, q, "true", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
		})
	}
}

func TestManualWindowInvalidSavedConfig(t *testing.T) {
	for _, window := range []string{`[]`, `{"start_time":"23:00"}`, `{"start_time":"23:00","end_time":"02:00","days_of_week":null}`, `{"start_time":"23:00","end_time":"02:00","days_of_week":["Monday"]}`} {
		t.Run(window, func(t *testing.T) {
			q, token, _ := runExecutorFixture(t)
			execQueue(t, q, `UPDATE executors SET update_mode='maintenance_window',maintenance_window=?`, window)
			if _, e := q.RunExecutor(t.Context(), token, 1); e == nil {
				t.Fatal("invalid config enqueued")
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
		})
	}
}
