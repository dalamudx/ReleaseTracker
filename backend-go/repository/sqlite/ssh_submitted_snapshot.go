package sqlite

import (
	"context"
	"database/sql"
)

// Only the task's own encrypted pre-update point may be released after native readiness.
func (q *Queue) sshSubmittedSnapshot(ctx context.Context, tx *sql.Tx, task, run, executor int64) (int64, error) {
	var id int64
	var identity string
	if e := tx.QueryRowContext(ctx, `SELECT s.id,json_extract(t.payload,'$.config_identity') FROM tasks t JOIN executor_snapshots s ON s.id=json_extract(t.result,'$.snapshot_id') WHERE t.id=? AND t.kind='deploy' AND json_extract(t.result,'$.mutation_started')=1 AND json_extract(t.result,'$.run_id')=? AND s.executor_run_id=? AND s.executor_id=? AND s.locked=1 AND s.trigger='pre_update'`, task, run, run, executor).Scan(&id, &identity); e != nil {
		return 0, errWriteBlocked
	}
	current, e := readExecutorSnapshot(ctx, tx, executor, true, true)
	if e != nil {
		return 0, e
	}
	if current.Identity != identity {
		return 0, errPayloadChanged
	}
	host, e := q.sshOwnerForSnapshot(ctx, tx, executor, id)
	if e != nil {
		return 0, e
	}
	payload, e := q.verifiedSnapshot(ctx, tx.QueryRowContext, executor, id, true)
	if e != nil {
		return 0, e
	}
	if !sameBindingJSON(payload["connection_id"], host.target.ID) || !sameBindingJSON(payload["connection_identity"], host.target.SSHSnapshotIdentity()) || !validSSHPointLock(host.owner, payload) {
		return 0, errSSHOwner
	}
	return id, nil
}
