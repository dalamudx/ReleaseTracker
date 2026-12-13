package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/policy"
	"github.com/fernet/fernet-go"
	"golang.org/x/crypto/bcrypt"
)

const bootstrapAdminInitializedKey = "system.bootstrap_admin_initialized"
const adminSetupPendingKey = "system.admin_setup_pending"

// EnsureFreshSystemSecrets generates system-secrets.json only for a brand-new installation
// with zero existing encrypted records. Missing keys next to an already-populated database fail closed.
func EnsureFreshSystemSecrets(ctx context.Context, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	secretsPath := filepath.Join(dir, "system-secrets.json")
	if _, err := os.Lstat(secretsPath); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dbPath := filepath.Join(dir, "releases.db")
	if info, err := os.Stat(dbPath); err == nil && info.Size() > 0 {
		db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String())
		if err != nil {
			return err
		}
		defer db.Close()
		rows, err := db.QueryContext(ctx, keyInventory)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var kind string
			var value sql.NullString
			if err := rows.Scan(&kind, &value); err != nil {
				return err
			}
			token := value.String
			if kind == "legacy" && !strings.HasPrefix(token, "gAAAAA") {
				continue
			}
			if kind == "metrics" {
				_, rest, _ := strings.Cut(token, ":")
				if rest == "" {
					continue
				}
			}
			if kind == "snapshot" {
				var env map[string]json.RawMessage
				var typ string
				if json.Unmarshal([]byte(token), &env) == nil {
					_ = json.Unmarshal(env["kind"], &typ)
				}
				if typ != "executor_encrypted_v1" && typ != "ssh_compose_encrypted_v1" {
					continue
				}
			}
			return errors.New("system-secrets.json is missing for a database containing encrypted records; refusing to generate replacement keys")
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	var jwtBytes [32]byte
	if _, err := rand.Read(jwtBytes[:]); err != nil {
		return err
	}
	var fk fernet.Key
	if err := fk.Generate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(map[string]string{
		"jwt_secret":     hex.EncodeToString(jwtBytes[:]),
		"encryption_key": fk.Encode(),
	}, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".system-secrets-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, secretsPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// EnsureAdminUser bootstraps or validates the single persisted administrator identity.
func (q *Queue) EnsureAdminUser(ctx context.Context) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		nowISO := q.now().UTC().Format("2006-01-02T15:04:05")
		readSetting := func(key string) (string, bool, error) {
			var val string
			err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", key).Scan(&val)
			if errors.Is(err, sql.ErrNoRows) {
				return "", false, nil
			}
			if err != nil {
				return "", false, err
			}
			return val, true, nil
		}
		enforceLegacyReset := func(uid int64, hash string) error {
			if hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(LegacyAdminPassword)) != nil {
				return nil
			}
			if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES(?,'true',?)", adminPasswordResetReqKey, nowISO); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id=?", uid)
			return err
		}
		persistIdentity := func(uid int64) error {
			_, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES(?,?,?),(?,'true',?)",
				adminUserIDSettingKey, strconv.FormatInt(uid, 10), nowISO, bootstrapAdminInitializedKey, nowISO)
			return err
		}

		if rawID, ok, err := readSetting(adminUserIDSettingKey); err != nil {
			return err
		} else if ok && strings.TrimSpace(rawID) != "" {
			uid, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
			if err != nil {
				return fmt.Errorf("invalid %s: %w", adminUserIDSettingKey, err)
			}
			var hash string
			if err := tx.QueryRowContext(ctx, "SELECT password_hash FROM users WHERE id=?", uid).Scan(&hash); errors.Is(err, sql.ErrNoRows) {
				return errors.New("Configured system.admin_user_id does not reference an existing user")
			} else if err != nil {
				return err
			}
			if _, initOK, err := readSetting(bootstrapAdminInitializedKey); err != nil {
				return err
			} else if !initOK {
				if err := persistIdentity(uid); err != nil {
					return err
				}
			}
			return enforceLegacyReset(uid, hash)
		}

		var legacyID int64
		var legacyHash string
		if err := tx.QueryRowContext(ctx, "SELECT id, password_hash FROM users WHERE username='admin'").Scan(&legacyID, &legacyHash); err == nil {
			if err := persistIdentity(legacyID); err != nil {
				return err
			}
			return enforceLegacyReset(legacyID, legacyHash)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		if _, initOK, err := readSetting(bootstrapAdminInitializedKey); err != nil {
			return err
		} else if initOK {
			return errors.New("Bootstrap admin initialization has already completed, but the admin user is missing; refusing to create a new credential")
		}

		var users int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&users); err != nil {
			return err
		}
		if users != 0 {
			return errors.New("cannot identify the existing administrator")
		}
		// Only the setup transaction or the recovery CLI can set a usable password.
		hashed, err := bcrypt.GenerateFromPassword([]byte(rand.Text()), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO users(username,email,password_hash,status,created_at) VALUES('admin','admin@example.com',?,'active',?)", string(hashed), nowISO)
		if err != nil {
			return err
		}
		uid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES(?,'true',?)`, adminSetupPendingKey, nowISO); err != nil {
			return err
		}
		return persistIdentity(uid)
	})
}

func (q *Queue) AdminSetupPending(ctx context.Context) (bool, error) {
	var pending bool
	err := q.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM settings WHERE key=?)`, adminSetupPendingKey).Scan(&pending)
	return pending, err
}

// PreviewReader exposes read-only query methods backed by the live Queue database handle.
func (q *Queue) PreviewReader() *Preview {
	return &Preview{db: q.db, jwtSecret: string(q.JWTKey()), legacy: q.legacy, now: q.now}
}

// SessionReader returns an identity.Reader backed by this Queue.
func (q *Queue) SessionReader() identity.Reader {
	return sessionQueries{q.db}
}

// CurrentLogLevel returns the saved system.log_level setting, defaulting to INFO.
func (q *Queue) CurrentLogLevel(ctx context.Context) string {
	v, err := q.SettingValue(ctx, policy.LogLevelKey)
	if err != nil || strings.TrimSpace(v) == "" {
		return "INFO"
	}
	return strings.TrimSpace(v)
}
