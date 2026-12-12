package sqlite

import (
	"context"
	"database/sql"
)

func (p *Preview) readSelections(ctx context.Context, trackerID int64) ([]snapshotRow, error) {
	return loadSelections(ctx, trackerID, p.db.QueryContext)
}

func storedDeploymentSnapshot(ctx context.Context, tx *sql.Tx, id int64) (deploymentSnapshot, error) {
	return storedExecutorSnapshot(ctx, tx, id, false)
}

func (q *Queue) beginSourceRun(ctx context.Context, c Claim, source int64) (sourceRun, error) {
	return q.startSourceRead(ctx, c, source, nil)
}

func (q *Queue) readRecoverySnapshot(ctx context.Context, executor, id int64) (fields, error) {
	return q.recoverySnapshot(ctx, q.db.QueryRowContext, executor, id)
}
