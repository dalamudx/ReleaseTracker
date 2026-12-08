package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
)

func (q *Queue) Refresh(ctx context.Context, token string) (identity.TokenPair, error) {
	var pair identity.TokenPair
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		reset, err := (sessionQueries{tx}).PasswordResetRequired(ctx)
		if err != nil {
			return err
		}
		if reset {
			return identity.ErrReset
		}
		sub, err := identity.RefreshSubject([]byte(q.jwtSecret), token)
		if err != nil {
			return err
		}
		old := identity.TokenHash(token)
		var session int64
		err = tx.QueryRowContext(ctx, `SELECT s.id FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.refresh_token_hash=? AND CAST(u.id AS TEXT)=? AND COALESCE(NULLIF(u.status,''),'active')='active'`, old, sub).Scan(&session)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrRefresh
		}
		if err != nil {
			return err
		}
		now := time.Now()
		pair, err = identity.NewPair([]byte(q.jwtSecret), sub, now)
		if err != nil {
			return err
		}
		expiry := now.Add(time.Duration(pair.ExpiresIn) * time.Second).Local().Format("2006-01-02T15:04:05")
		res, err := tx.ExecContext(ctx, `UPDATE sessions SET token_hash=?,refresh_token_hash=?,expires_at=? WHERE id=? AND refresh_token_hash=?`, identity.TokenHash(pair.Access), identity.TokenHash(pair.Refresh), expiry, session, old)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return identity.ErrRefresh
		}
		return nil
	})
	if err != nil {
		return identity.TokenPair{}, err
	}
	return pair, nil
}
