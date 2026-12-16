package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
)

func (q *Queue) SetSnapshotLocked(ctx context.Context, token string, executor, snapshot int64, locked bool) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
			return e
		}
		var kind string
		e := tx.QueryRowContext(ctx, `SELECT deployment_environment_type FROM executors WHERE id=?`, executor).Scan(&kind)
		if errors.Is(e, sql.ErrNoRows) {
			return taskmgmt.ErrExecutorMissing
		}
		if e != nil {
			return e
		}
		if !locked && kind == "ssh" {
			return taskmgmt.ErrSnapshotRecoveryRequired
		}
		result, e := tx.ExecContext(ctx, `UPDATE executor_snapshots SET locked=?,updated_at=? WHERE id=? AND executor_id=?`, locked, q.now().Local().Format("2006-01-02T15:04:05.999999"), snapshot, executor)
		if e != nil {
			return e
		}
		n, e := result.RowsAffected()
		if e == nil && n == 0 {
			return taskmgmt.ErrSnapshotMissing
		}
		return e
	})
}
