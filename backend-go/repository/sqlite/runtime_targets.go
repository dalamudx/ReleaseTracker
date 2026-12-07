package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
)

// TargetMaterial authorizes the inventory read against the same snapshot as its saved connection.
func (q *Queue) TargetMaterial(ctx context.Context, token string, id int64) (runtimeconn.Material, error) {
	tx, e := q.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return runtimeconn.Material{}, e
	}
	defer tx.Rollback()
	if _, e = (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true); e != nil {
		return runtimeconn.Material{}, e
	}
	m, e := q.runtimeMaterial(ctx, tx.QueryRowContext, id)
	if errors.Is(e, sql.ErrNoRows) {
		return runtimeconn.Material{}, runtimeconn.ErrConnectionMissing
	}
	return m, e
}
