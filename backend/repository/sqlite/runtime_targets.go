package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
)

// TargetMaterial authorizes the inventory read against the same snapshot as its saved connection.
func (q *Queue) TargetMaterial(ctx context.Context, token string, id int64) (deployenv.Material, error) {
	tx, e := q.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return deployenv.Material{}, e
	}
	defer tx.Rollback()
	if _, e = (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
		return deployenv.Material{}, e
	}
	m, e := q.runtimeMaterial(ctx, tx.QueryRowContext, id)
	if errors.Is(e, sql.ErrNoRows) {
		return deployenv.Material{}, deployenv.ErrConnectionMissing
	}
	return m, e
}
