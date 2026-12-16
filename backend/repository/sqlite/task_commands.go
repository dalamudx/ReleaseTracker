package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
	"slices"
	"strings"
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
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
			return e
		}
		var e error
		cancelled, e = cancelTaskTx(ctx, tx, id, q.now())
		return e
	})
	return cancelled && e == nil, e
}

// ResolveFailure acknowledges the alert without changing execution evidence or notification timestamps.
func (q *Queue) ResolveFailure(ctx context.Context, token string, id int64, note string) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		admin, err := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(coalesce(nullif(result,'null'),'{}'),
			'$.failure_resolution',json_object('actor',?,'at',?,'note',?)) WHERE id=? AND `+unresolvedExecution,
			admin.Username, epoch(q.now()), strings.TrimSpace(note), id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return taskmgmt.ErrFailureClosed
		}
		return nil
	})
}

func (q *Queue) RetryFetchTask(ctx context.Context, token string, id int64) (taskmgmt.Receipt, error) {
	var receipt taskmgmt.Receipt
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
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
		r, e := (trackerCommands{tx, q.now(), q}).check(ctx, p.Name, p.Sources)
		receipt = taskmgmt.Receipt{ID: r.ID, State: r.State}
		return e
	})
	if e != nil {
		return taskmgmt.Receipt{}, e
	}
	return receipt, nil
}

// RecheckBaseline schedules evidence collection only; it never requeues a deployment or alters its receipt.
func (q *Queue) RecheckBaseline(ctx context.Context, token string, id int64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
			return e
		}
		var kind, state string
		var raw *string
		e := tx.QueryRowContext(ctx, `SELECT kind,state,result FROM tasks WHERE id=?`, id).Scan(&kind, &state, &raw)
		if errors.Is(e, sql.ErrNoRows) {
			return taskmgmt.ErrMissing
		}
		if e != nil {
			return e
		}
		result, e := materialJSON(raw)
		if e != nil {
			return e
		}
		if kind != "deploy" || (state != "succeeded" && state != "skipped") || !slices.Contains([]any{"pending", "review_required", "needs_attention"}, result["baseline_status"]) {
			return taskmgmt.ErrBaselineRecheck
		}
		now := epoch(q.now())
		result["baseline_status"] = "pending"
		result["baseline_next_attempt"] = now
		result["baseline_attempts"] = 0
		updated, e := json.Marshal(result)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `UPDATE tasks SET result=?,updated_at=? WHERE id=?`, string(updated), now, id)
		return e
	})
}
