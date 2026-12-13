package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/identity"
)

func (p *Preview) JWTVerificationKey() []byte { return []byte(p.jwtSecret) }

func (p *Preview) PasswordResetRequired(ctx context.Context) (bool, error) {
	if err := p.checkFiles(); err != nil {
		return false, err
	}
	return sessionQueries{p.db}.PasswordResetRequired(ctx)
}

type sessionQueries struct {
	db interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}
}

func (p sessionQueries) PasswordResetRequired(ctx context.Context) (bool, error) {
	var reset bool
	err := p.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM settings WHERE key IN (?,?))`, adminPasswordResetReqKey, adminSetupPendingKey).Scan(&reset)
	return reset, err
}

// Python stores session expiry in local wall time, but offset-aware values keep their offset.
func legacyTime(s string) (time.Time, string, error) {
	s = strings.Replace(s, " ", "T", 1)
	v, err := time.Parse(time.RFC3339Nano, s)
	aware := err == nil
	if !aware {
		v, err = time.ParseInLocation("2006-01-02T15:04:05", s, time.Local)
	}
	if err != nil {
		return v, "", err
	}
	layout := "2006-01-02T15:04:05"
	if v.Nanosecond() != 0 {
		layout += ".000000"
	}
	if aware {
		layout += "Z07:00"
	}
	return v, v.Format(layout), nil
}

func (p *Preview) Session(ctx context.Context, hash string) (*identity.Session, error) {
	return sessionQueries{p.db}.Session(ctx, hash)
}
func (p sessionQueries) Session(ctx context.Context, hash string) (*identity.Session, error) {
	var s identity.Session
	var expires string
	var admin sql.NullString
	u := &s.User
	err := p.db.QueryRowContext(ctx, `SELECT u.id,u.username,u.email,u.oauth_provider,u.oauth_sub,u.avatar_url,COALESCE(NULLIF(u.status,''),'active'),u.created_at,NULLIF(u.last_login_at,''),s.expires_at,(SELECT value FROM settings WHERE key='system.admin_user_id') FROM sessions s JOIN users u ON s.user_id=u.id WHERE s.token_hash=?`, hash).Scan(&u.ID, &u.Username, &u.Email, &u.Provider, &u.Subject, &u.Avatar, &u.Status, &u.Created, &u.LastLogin, &expires, &admin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.Expires, _, err = legacyTime(expires)
	if err != nil {
		return nil, err
	}
	_, u.Created, err = legacyTime(u.Created)
	if err != nil {
		return nil, err
	}
	if u.LastLogin != nil {
		_, *u.LastLogin, err = legacyTime(*u.LastLogin)
		if err != nil {
			return nil, err
		}
	}
	id, err := strconv.ParseInt(strings.TrimSpace(admin.String), 10, 64)
	s.Admin = err == nil && id > 0 && id == u.ID
	return &s, nil
}
