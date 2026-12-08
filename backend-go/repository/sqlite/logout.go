package sqlite

import (
	"context"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
)

// Logout revokes only the presented access token and its paired refresh token.
func (q *Queue) Logout(ctx context.Context, token string) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash=?`, identity.TokenHash(token))
	return err
}
