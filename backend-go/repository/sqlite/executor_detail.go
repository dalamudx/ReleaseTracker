package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
)

func (p *Preview) Executor(ctx context.Context, id int64) (fields, error) {
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	item, err := executorListItem(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, executormgmt.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"channel_name", "compose_ownership", "invalid_config_error"} {
		delete(item, key)
	}
	runs, err := executorHistoryItems(ctx, tx, " WHERE executor_id=?", id, 1, 0)
	if err != nil {
		return nil, err
	}
	item["latest_run"] = nil
	if len(runs) > 0 {
		item["latest_run"] = runs[0]
	}
	return item, nil
}
