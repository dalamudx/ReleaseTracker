package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

var errRunActive = errors.New("previous_run_interrupted")

// PrepareDeploymentRun pairs the first registered attempt's run with a durable NOT-written receipt. It does not grant write authority. Never replace an existing run or an uncertain attempt.
func (q *Queue) PrepareDeploymentRun(ctx context.Context, c Claim, ev deployplan.Evidence) (int64, error) {
	var run int64
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		now := q.now()
		stamp := epoch(now)
		plan, e := verifyDeploymentApproval(ctx, tx, c, ev, stamp)
		if e != nil {
			return e
		}
		date := now.Local().Format("2006-01-02T15:04:05.999999")
		result, e := tx.ExecContext(ctx, `INSERT INTO executor_run_history(executor_id,started_at,status,diagnostics,created_at)
SELECT p.executor_id,?,'queued',json_object('run_trigger',CASE json_type(t.payload,'$.manual') WHEN 'true' THEN 'manual' ELSE 'automatic' END),? FROM deployment_plans p JOIN tasks t ON t.id=p.task_id JOIN task_attempts a ON a.task_id=t.id AND a.attempt=t.attempts AND a.owner=t.owner AND a.state='running' AND a.finished_at IS NULL
WHERE p.id=? AND t.attempts=1 AND json_type(t.payload,'$.manual') IN ('true','false') AND json_type(t.result,'$.run_id') IS NULL AND NOT EXISTS(SELECT 1 FROM executor_run_history r WHERE r.executor_id=p.executor_id AND r.status IN ('queued','running','health_checking'))`, date, date, plan)
		if e != nil {
			return e
		}
		n, e := result.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return errRunActive
		}
		run, e = result.LastInsertId()
		if e != nil {
			return e
		}
		r, e := tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(COALESCE(result,'{}'),'$.run_id',?,'$.mutation_started',json('false')),updated_at=? WHERE `+owned, run, stamp, c.ID, c.Owner, epoch(q.now()))
		if e != nil {
			return e
		}
		n, e = r.RowsAffected()
		if e == nil && n != 1 {
			return errLeaseLost
		}
		if intent, ok := ev.Configuration["replica_intent"].(fields); e == nil && ok && ev.Recovery == "stack_config" {
			// This is reviewed pre-write evidence, never a submission or permission to replay.
			b, err := json.Marshal(intent)
			if err != nil {
				return err
			}
			_, e = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.stack_replica_intent',json(?)) WHERE id=?`, string(b), c.ID)
		}
		return e
	})
	if e != nil {
		return 0, e
	}
	return run, nil
}
