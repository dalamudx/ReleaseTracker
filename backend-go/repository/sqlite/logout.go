package sqlite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
)

// Logout revokes only the presented access token and its paired refresh token.
func (q *Queue) Logout(ctx context.Context, token string) error {
	hash := sha256.Sum256([]byte(token))
	_, err := q.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash=?`, hex.EncodeToString(hash[:]))
	return err
}
