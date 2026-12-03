// Package identity authenticates existing access tokens without issuing or refreshing them.
package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/identity"
	"github.com/golang-jwt/jwt/v5"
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
	Reader Reader
	Key    []byte
}

func (a Access) Read(ctx context.Context, token string, admin bool) (*identity.User, error) {
	if a.Reader == nil || len(a.Key) == 0 {
		return nil, ErrUnavailable
	}
	reset, err := a.Reader.PasswordResetRequired(ctx)
	if err != nil {
		return nil, ErrUnavailable
	}
	if reset {
		return nil, ErrReset
	}
	var claims struct {
		jwt.RegisteredClaims
		Type string `json:"type"`
	}
	_, err = jwt.ParseWithClaims(token, &claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Header["crit"]; ok {
			return nil, ErrInvalid
		}
		return a.Key, nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil || claims.Subject == "" {
		return nil, ErrInvalid
	}
	hash := sha256.Sum256([]byte(token))
	session, err := a.Reader.Session(ctx, hex.EncodeToString(hash[:]))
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
