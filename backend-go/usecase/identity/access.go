// Package identity authenticates existing access tokens without issuing or refreshing them.
package identity

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/identity"
)

var (
	ErrInvalid     = errors.New("Invalid token")
	ErrRevoked     = errors.New("Session expired or invalid")
	ErrExpired     = errors.New("Session expired")
	ErrReset       = errors.New("Administrator password reset is required")
	ErrForbidden   = errors.New("Admin access required")
	ErrUnavailable = errors.New("Storage service is not initialized")
)

type Reader interface {
	PasswordResetRequired(context.Context) (bool, error)
	Session(context.Context, string) (*identity.Session, error)
}
type Access struct {
	Reader  Reader
	Key     []byte
	KeyFunc func() []byte
}

func (a Access) Read(ctx context.Context, token string, admin bool) (*identity.User, error) {
	key := a.Key
	if a.KeyFunc != nil {
		key = a.KeyFunc()
	}
	if a.Reader == nil || len(key) == 0 {
		return nil, ErrUnavailable
	}
	reset, err := a.Reader.PasswordResetRequired(ctx)
	if err != nil {
		return nil, ErrUnavailable
	}
	if reset {
		return nil, ErrReset
	}
	claims, err := verifiedClaims(key, token)
	if err != nil || claims.Subject == "" {
		return nil, ErrInvalid
	}
	session, err := a.Reader.Session(ctx, TokenHash(token))
	if err != nil {
		return nil, ErrUnavailable
	}
	if session == nil {
		return nil, ErrRevoked
	}
	if time.Now().After(session.Expires) {
		return nil, ErrExpired
	}
	u := &session.User
	if claims.Type != "access" || claims.Subject != strconv.FormatInt(u.ID, 10) || u.Status != "active" {
		return nil, ErrInvalid
	}
	if admin && !session.Admin {
		return nil, ErrForbidden
	}
	return u, nil
}
