package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
	"time"
)

type trackerCommands struct {
	tx  *sql.Tx
	now time.Time
	q   *Queue
}

// Authorization, scope, enqueue/reuse and the state returned in the receipt share one immediate transaction.
func (q *Queue) AdminTransaction(ctx context.Context, fn func(identity.Access, uc.Commands) error) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		return fn(identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}, trackerCommands{tx, q.now(), q})
	})
}
func (w trackerCommands) Check(ctx context.Context, name string) (uc.Receipt, error) {
	return w.check(ctx, name, nil)
}

func (w trackerCommands) check(ctx context.Context, name string, sources []int64) (uc.Receipt, error) {
	var receipt uc.Receipt
	in, e := buildFetch(ctx, w.tx, FetchRequest{Tracker: name, Mode: "manual", SourceIDs: sources})
	switch {
	case errors.Is(e, errFetchNotFound):
		return receipt, uc.ErrMissing
	case errors.Is(e, errFetchDisabled):
		return receipt, uc.ErrDisabled
	case errors.Is(e, errFetchSources):
		return receipt, uc.ErrSources
	case e != nil:
		return receipt, e
	}
	receipt.ID, e = enqueueTx(ctx, w.tx, in, w.now)
	if e == nil {
		e = w.tx.QueryRowContext(ctx, `SELECT state FROM tasks WHERE id=?`, receipt.ID).Scan(&receipt.State)
	}
	return receipt, e
}
