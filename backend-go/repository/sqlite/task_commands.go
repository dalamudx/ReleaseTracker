package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"time"
)

func cancelTaskTx(ctx context.Context, tx *sql.Tx, id int64, now time.Time) (bool, error) {
	r, e := tx.ExecContext(ctx, `UPDATE tasks SET state='cancelled',approval_pending=0,updated_at=? WHERE id=? AND state IN ('queued','retry_wait')`, epoch(now), id)
	if e != nil {
		return false, e
	}
	n, e := r.RowsAffected()
	if e != nil || n == 0 {
		return false, e
	}
	_, e = tx.ExecContext(ctx, `UPDATE deployment_plans SET state='cancelled' WHERE task_id=? AND state IN ('pending','approved','blocked')`, id)
	return e == nil, e
}

func (q *Queue) CancelTask(ctx context.Context, token string, id int64) (bool, error) {
	var cancelled bool
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true); e != nil {
			return e
		}
		var e error
		cancelled, e = cancelTaskTx(ctx, tx, id, q.now())
		return e
	})
	return cancelled && e == nil, e
}

func (q *Queue) RetryFetchTask(ctx context.Context, token string, id int64) (taskmgmt.Receipt, error) {
	var receipt taskmgmt.Receipt
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true); e != nil {
			return e
		}
		var raw []byte
		e := tx.QueryRowContext(ctx, `SELECT payload FROM tasks WHERE id=? AND kind='fetch' AND state='failed'`, id).Scan(&raw)
		if errors.Is(e, sql.ErrNoRows) {
			return taskmgmt.ErrNotRetryable
		}
		if e != nil {
			return e
		}
		p, e := decodeFetch(raw)
		if e != nil {
			return e
		}
		// Retry keeps the failed attempt's source set, but obtains current configuration and fresh retry budgets.
		r, e := (trackerCommands{tx, q.now()}).check(ctx, p.Name, p.Sources)
		receipt = taskmgmt.Receipt{ID: r.ID, State: r.State}
		return e
	})
	if e != nil {
		return taskmgmt.Receipt{}, e
	}
	return receipt, nil
}
