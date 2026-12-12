package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
	"reflect"
)

// ExecuteClaimedSSHRecovery consumes an explicit recovery task only. The snapshot remains locked until native verification and remote unlock both succeed.
func (q *Queue) ExecuteClaimedSSHRecovery(ctx context.Context, c Claim, apply runtimeconn.SSHRecoveryApply) error {
	if apply == nil || c.Kind != "recover" {
		return errWriteBlocked
	}
	var before sshRecoveryInputs
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var one int
		if e := tx.QueryRowContext(ctx, `SELECT 1 FROM tasks WHERE `+owned+` AND kind='recover' AND attempts=0 AND max_retries=0 AND approval_pending=0 AND NOT EXISTS(SELECT 1 FROM settings WHERE key='restore.review_required')`, c.ID, c.Owner, epoch(q.now())).Scan(&one); e != nil {
			return errLeaseLost
		}
		var e error
		before, e = q.loadSSHRecovery(ctx, tx, c.ID)
		return e
	})
	if err != nil {
		return err
	}
	started := false
	checkpoint := func(writeCtx context.Context) error {
		e := q.transaction(writeCtx, func(tx *sql.Tx) error {
			if started {
				return errAlreadyStarted
			}
			current, e := q.loadSSHRecovery(writeCtx, tx, c.ID)
			if e != nil {
				return e
			}
			if !reflect.DeepEqual(current, before) {
				return errPayloadChanged
			}
			now := epoch(q.now())
			r, e := tx.ExecContext(writeCtx, beginRecoveryAttemptSQL, now, before.scope, c.ID, c.Owner, now, before.executor, before.executor, before.executor, before.executor)
			if e != nil {
				return e
			}
			if n, e := r.RowsAffected(); e != nil || n != 1 {
				return errWriteBlocked
			}
			if _, e = tx.ExecContext(writeCtx, `INSERT INTO task_attempts(task_id,attempt,owner,started_at,state) VALUES(?,1,?,?,'running')`, c.ID, c.Owner, now); e != nil {
				return e
			}
			_, e = tx.ExecContext(writeCtx, `UPDATE tasks SET result=json_object('phase','recovering','snapshot_id',?,'mutation_started',json('true')) WHERE id=?`, before.snapshot, c.ID)
			return e
		})
		if e == nil {
			started = true
		}
		return e
	}
	err = apply(ctx, before.host.target, before.host.jump, before.host.ref, before.host.owner, before.payload, before.action, checkpoint)
	if !started {
		if err == nil {
			return errWriteBlocked
		}
		return err
	}
	if err != nil {
		code := "recovery_failed"
		_, finish := q.Finish(ctx, c, Completion{State: "needs_attention", Code: &code})
		return errors.Join(err, finish)
	}
	return q.transaction(ctx, func(tx *sql.Tx) error {
		current, e := q.loadSSHRecovery(ctx, tx, c.ID)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(current, before) {
			return errPayloadChanged
		}
		unlock := before.action == "verify_and_unlock"
		status := "files_restored"
		if unlock {
			status = "verified"
		}
		now := epoch(q.now())
		var result string
		e = tx.QueryRowContext(ctx, `UPDATE tasks SET state='succeeded',owner=NULL,lease_until=NULL,updated_at=?,error_code=NULL,message=NULL,result=json_object('mutation_started',json('true'),'status',?,'lock_retained',json(CASE WHEN ? THEN 'false' ELSE 'true' END),'containers_restored',json('false')) WHERE `+owned+` AND attempts=1 AND json_extract(result,'$.mutation_started')=1 AND json_extract(result,'$.snapshot_id')=? RETURNING result`, now, status, unlock, c.ID, c.Owner, now, before.snapshot).Scan(&result)
		if errors.Is(e, sql.ErrNoRows) {
			return errLeaseLost
		}
		if e != nil {
			return e
		}
		r, e := tx.ExecContext(ctx, `UPDATE task_attempts SET state='succeeded',finished_at=?,result=? WHERE task_id=? AND owner=? AND attempt=1 AND finished_at IS NULL`, now, result, c.ID, c.Owner)
		if e != nil {
			return e
		}
		if n, e := r.RowsAffected(); e != nil || n != 1 {
			return errLeaseLost
		}
		if !unlock {
			return nil
		}
		if _, e = tx.ExecContext(ctx, `UPDATE executor_snapshots SET locked=0,updated_at=? WHERE id=? AND executor_id=? AND locked=1`, q.now().Local().Format("2006-01-02T15:04:05.999999"), before.snapshot, before.executor); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `UPDATE tasks SET state='failed',error_code='operator_reconciled' WHERE id<? AND kind IN ('deploy','recover') AND state='needs_attention' AND json_extract(payload,'$.executor_id')=? AND json_extract(payload,'$.config_identity')=?`, c.ID, before.executor, before.identity)
		return e
	})
}
