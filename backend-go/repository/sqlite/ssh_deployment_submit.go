package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"reflect"
)

// SubmitSSHDeployment joins an already prepared run to the adapter's locked write checkpoint.
// The caller owns lease heartbeats and settlement; a receipt returned with an error forbids replay.
func (q *Queue) SubmitSSHDeployment(ctx context.Context, c Claim, run int64, apply deployplan.SSHDeploymentApply) (DeploymentWrite, deployplan.SSHDeploymentResult, error) {
	var receipt DeploymentWrite
	var zero deployplan.SSHDeploymentResult
	if apply == nil || c.Kind != "deploy" || run <= 0 {
		return receipt, zero, errWriteBlocked
	}
	var before sshTaskInputs
	var executor int64
	var markers map[string]string
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		now := epoch(q.now())
		if e := tx.QueryRowContext(ctx, `SELECT r.executor_id FROM tasks t JOIN executor_run_history r ON r.id=json_extract(t.result,'$.run_id') WHERE t.id=? AND t.kind='deploy' AND t.state='running' AND t.owner=? AND t.lease_until>? AND t.approval_pending=0 AND t.attempts=1 AND json_type(t.result,'$.mutation_started')='false' AND r.id=? AND r.status IN ('queued','running') AND r.finished_at IS NULL AND EXISTS(SELECT 1 FROM deployment_plans p WHERE p.id=(SELECT max(id) FROM deployment_plans WHERE task_id=t.id) AND p.state='approved' AND p.expires_at>?)`, c.ID, c.Owner, now, run, now).Scan(&executor); e != nil {
			return errWriteBlocked
		}
		var e error
		before, e = q.sshTaskInputs(ctx, tx, executor, c.ID)
		if e == nil {
			markers, e = stackOwner(ctx, tx, c.ID)
		}
		return e
	})
	if err != nil {
		return receipt, zero, err
	}
	checked, skipped := false, false
	result, err := apply(ctx, before.host.target, before.host.jump, before.host.ref, before.host.owner, q.JWTKey(), before.bindings, markers, func(ctx context.Context, p deployplan.SSHDeploymentPoint) error {
		if checked || p.Owner != before.host.owner {
			return errWriteBlocked
		}
		checked = true
		if p.NoChange {
			e := q.transaction(ctx, func(tx *sql.Tx) error {
				current, e := q.sshTaskInputs(ctx, tx, executor, c.ID)
				if e != nil {
					return e
				}
				if !reflect.DeepEqual(current, before) {
					return errPayloadChanged
				}
				_, e = verifyDeploymentApproval(ctx, tx, c, p.Evidence, epoch(q.now()))
				return e
			})
			skipped = e == nil
			return e
		}
		baseline, e := json.Marshal(p.Baseline)
		if e != nil {
			return e
		}
		receipt, e = q.checkpointDeploymentWrite(ctx, c, run, p.Evidence, baseline, nil, &sshWritePoint{before: before, payload: p.Snapshot})
		return e
	})
	if err != nil {
		return receipt, zero, err
	}
	if !checked || result.Skipped != skipped || !skipped && receipt.task == 0 {
		return receipt, zero, errWriteBlocked
	}
	return receipt, result, nil
}
