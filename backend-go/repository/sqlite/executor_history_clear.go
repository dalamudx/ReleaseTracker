package sqlite

import (
	"context"
	"database/sql"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
)

func (q *Queue) ClearExecutorHistory(ctx context.Context, token string, executor int64) (int64, error) {
	var deleted int64
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true); e != nil {
			return e
		}
		var exists bool
		if e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM executors WHERE id=?)`, executor).Scan(&exists); e != nil {
			return e
		}
		if !exists {
			return executormgmt.ErrNotFound
		}
		result, e := tx.ExecContext(ctx, `DELETE FROM executor_run_history
 WHERE executor_id=? AND status IN ('success','skipped','failed')
 AND id != COALESCE((SELECT MAX(h.id) FROM executor_run_history h WHERE h.executor_id=executor_run_history.executor_id AND h.status!='skipped'),-1)
 AND NOT EXISTS (SELECT 1 FROM executor_snapshots s WHERE s.executor_run_id=executor_run_history.id)
 AND NOT EXISTS (SELECT 1 FROM executor_notification_intents n WHERE n.run_id=executor_run_history.id)
 AND NOT EXISTS (SELECT 1 FROM deployment_observations o WHERE o.run_id=executor_run_history.id)
 AND NOT EXISTS (SELECT 1 FROM tasks t WHERE json_extract(t.result,'$.run_id')=executor_run_history.id)
 AND NOT EXISTS (SELECT 1 FROM executor_notification_outbox n WHERE n.run_id=executor_run_history.id)
 AND NOT EXISTS (SELECT 1 FROM executor_snapshot_claims c WHERE c.executor_run_id=executor_run_history.id)`, executor)
		if e != nil {
			return e
		}
		deleted, e = result.RowsAffected()
		return e
	})
	if e != nil {
		return 0, e
	}
	return deleted, nil
}
