package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"golang.org/x/crypto/bcrypt"
	msqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const bcryptCost = 12

func (q *Queue) Login(ctx context.Context, username, password string, agent, peer *string) (identity.LoginResult, error) {
	checkReset := func(s sessionQueries) error {
		reset, err := s.PasswordResetRequired(ctx)
		if err != nil {
			return err
		}
		if reset {
			return identity.ErrReset
		}
		return nil
	}
	var out identity.LoginResult
	if err := checkReset(sessionQueries{q.db}); err != nil {
		return out, err
	}
	var hash sql.NullString
	var id int64
	err := q.db.QueryRowContext(ctx, `SELECT id,password_hash FROM users WHERE username=?`, username).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return out, identity.ErrCredentials
	}
	if err != nil {
		return out, err
	}
	if !hash.Valid || bcrypt.CompareHashAndPassword([]byte(hash.String), []byte(password)) != nil {
		return out, identity.ErrCredentials
	}
	// Do not hold the SQLite writer during bcrypt. Recheck the exact credential and reset marker before issuing a session.
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		s := sessionQueries{tx}
		if err := checkReset(s); err != nil {
			return err
		}
		var status string
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(status,''),'active') FROM users WHERE id=? AND username=? AND password_hash=?`, id, username, hash.String).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrCredentials
		}
		if err != nil {
			return err
		}
		if status != "active" {
			return identity.ErrInactive
		}
		out, err = q.createLoginSession(ctx, tx, id, agent, peer)
		return err
	})
	if err != nil {
		return identity.LoginResult{}, err
	}
	return out, nil
}

func (q *Queue) createLoginSession(ctx context.Context, tx *sql.Tx, id int64, agent, peer *string) (identity.LoginResult, error) {
	now := time.Now()
	pair, err := identity.NewPair(q.JWTKey(), strconv.FormatInt(id, 10), now)
	if err != nil {
		return identity.LoginResult{}, err
	}
	key := identity.TokenHash(pair.Access)
	_, err = tx.ExecContext(ctx, `INSERT INTO sessions(user_id,token_hash,refresh_token_hash,user_agent,ip_address,expires_at,created_at) VALUES(?,?,?,?,?,?,?)`,
		id, key, identity.TokenHash(pair.Refresh), agent, peer, now.Add(time.Duration(pair.ExpiresIn)*time.Second).Local().Format("2006-01-02T15:04:05"), now.Local().Format("2006-01-02T15:04:05.000000"))
	if err != nil {
		return identity.LoginResult{}, err
	}
	session, err := (sessionQueries{tx}).Session(ctx, key)
	if err != nil {
		return identity.LoginResult{}, err
	}
	if session == nil {
		return identity.LoginResult{}, identity.ErrUnavailable
	}
	return identity.LoginResult{User: session.User, Token: pair}, nil
}

func (q *Queue) CompleteAdminSetup(ctx context.Context, setup *identity.SetupCode, code, password string, agent, peer *string) (identity.LoginResult, error) {
	if err := setup.Validate(code, password); err != nil {
		return identity.LoginResult{}, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return identity.LoginResult{}, err
	}
	var out identity.LoginResult
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		// Recheck expiry after bcrypt and consume the marker in the same write as the session.
		if err := setup.Validate(code, password); err != nil {
			return err
		}
		var marker string
		err := tx.QueryRowContext(ctx, `DELETE FROM settings WHERE key=? AND value='true' RETURNING value`, adminSetupPendingKey).Scan(&marker)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrSetupComplete
		}
		if err != nil {
			return err
		}
		var id int64
		err = tx.QueryRowContext(ctx, `UPDATE users SET password_hash=? WHERE id=(SELECT value FROM settings WHERE key=?) AND username='admin' AND status='active' RETURNING id`, string(hash), adminUserIDSettingKey).Scan(&id)
		if err != nil {
			return err
		}
		out, err = q.createLoginSession(ctx, tx, id, agent, peer)
		return err
	})
	if err != nil {
		return identity.LoginResult{}, err
	}
	return out, nil
}
func (q *Queue) ChangePassword(ctx context.Context, token, oldPassword, newPassword string) error {
	access := identity.Access{Reader: sessionQueries{q.db}, Key: q.JWTKey()}
	u, err := access.Read(ctx, token, false)
	if err != nil {
		return err
	}
	var hash sql.NullString
	err = q.db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id=?`, u.ID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrInvalid
	}
	if err != nil {
		return err
	}
	if !hash.Valid || bcrypt.CompareHashAndPassword([]byte(hash.String), []byte(oldPassword)) != nil {
		return identity.ErrOldPassword
	}
	if err := identity.ValidateNewPassword(newPassword); err != nil {
		return err
	}
	nextHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcryptCost)
	if errors.Is(err, bcrypt.ErrPasswordTooLong) {
		return identity.ErrPasswordTooLong
	}
	if err != nil {
		return err
	}
	// Do not hold the SQLite writer during bcrypt. Recheck session, reset marker, and old hash before committing.
	return q.transaction(ctx, func(tx *sql.Tx) error {
		cur, err := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, false)
		if err != nil {
			return err
		}
		if cur.ID != u.ID {
			return identity.ErrInvalid
		}
		res, err := tx.ExecContext(ctx, `UPDATE users SET password_hash=? WHERE id=? AND password_hash=?`, string(nextHash), u.ID, hash.String)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return identity.ErrOldPassword
		}
		return nil
	})
}

func (q *Queue) UpdateProfile(ctx context.Context, id int64, change identity.ProfileChange) (identity.Profile, error) {
	var profile identity.Profile
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `UPDATE users SET email=COALESCE(?,email),
			avatar_url=CASE WHEN ? IS NULL THEN avatar_url ELSE NULLIF(?, '') END
			WHERE id=? AND id=(SELECT value FROM settings WHERE key=?)
			RETURNING email,avatar_url`, change.Email, change.Avatar, change.Avatar, id, adminUserIDSettingKey).Scan(&profile.Email, &profile.Avatar)
		if e, ok := errors.AsType[*msqlite.Error](err); ok && e.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
			return identity.ErrEmailTaken
		}
		return err
	})
	return profile, err
}
