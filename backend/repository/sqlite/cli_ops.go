package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/backup"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/observability"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/policy"
	"golang.org/x/crypto/bcrypt"
)

const (
	LegacyDBPathEnv           = "RELEASETRACKER_DB_PATH"
	LegacyPolicyImportedKey   = "system.legacy_policy_imported"
	PreMigrationBackupKey     = "system.pre_migration_backup"
	LegacyAdminPassword       = "admin"
	adminUserIDSettingKey     = "system.admin_user_id"
	adminPasswordResetReqKey  = "system.admin_password_reset_required"
	auditMaxForeignKeyReports = 50
)

// ForeignKeyViolation represents one row reported by PRAGMA foreign_key_check.
type ForeignKeyViolation struct {
	Table  string
	RowID  sql.NullInt64
	Parent string
	Key    sql.NullInt64
}

func resolveComparablePath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	if eval, err := filepath.EvalSymlinks(abs); err == nil {
		return eval
	}
	return abs
}

// RejectLegacyDatabaseOverride prevents an old override from silently selecting another database.
func RejectLegacyDatabaseOverride(dataDir, override string) error {
	raw := strings.TrimSpace(override)
	if raw == "" {
		return nil
	}
	fixedDB := resolveComparablePath(filepath.Join(dataDir, "releases.db"))
	candidate := resolveComparablePath(raw)
	if candidate == fixedDB {
		return nil
	}
	state := "is not mounted"
	if backup.IsRegularFile(candidate) {
		state = "still holds a database"
	}
	return fmt.Errorf(
		"%s is retired and %s %s. Verify the database, system secrets and backups in %s, then unset %s to use that directory.",
		LegacyDBPathEnv, candidate, state, dataDir, LegacyDBPathEnv,
	)
}

// StoredSettingReadOnly reads a single setting from dbPath without mutating or creating the file.
func StoredSettingReadOnly(ctx context.Context, dbPath, key string) (string, bool) {
	if !backup.IsRegularFile(dbPath) {
		return "", false
	}
	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return "", false
	}
	roURI := (&url.URL{Scheme: "file", Path: absDB, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", roURI)
	if err != nil {
		return "", false
	}
	defer db.Close()
	var val string
	if err := db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&val); err != nil {
		return "", false
	}
	return val, true
}

// PreMigrationBackupEnabled defaults to true unless explicitly set to "false".
func PreMigrationBackupEnabled(ctx context.Context, dbPath string) bool {
	val, ok := StoredSettingReadOnly(ctx, dbPath, PreMigrationBackupKey)
	return !ok || val != "false"
}

// ImportLegacySettings imports retired policy environment variables once into an existing database.
// It never creates or migrates a database or key file.
func ImportLegacySettings(ctx context.Context, dataDir string, lookupEnv func(string) (string, bool), now time.Time) (int, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	dbPath := filepath.Join(dataDir, "releases.db")
	keysPath := filepath.Join(dataDir, "system-secrets.json")
	if !backup.IsRegularFile(dbPath) {
		return 0, fmt.Errorf("%s is missing; start or migrate the service before importing", dbPath)
	}
	if !backup.IsRegularFile(keysPath) {
		return 0, fmt.Errorf("%s is missing; point the data directory at the existing installation", keysPath)
	}
	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return 0, err
	}
	rwURI := (&url.URL{Scheme: "file", Path: absDB, RawQuery: "mode=rw&_txlock=immediate&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", rwURI)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	saved := map[string]bool{}
	rows, err := tx.QueryContext(ctx, "SELECT key FROM settings")
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return 0, err
		}
		saved[k] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if saved[LegacyPolicyImportedKey] {
		return 0, nil
	}

	keys := make([]string, 0, len(policy.PolicyDefaults))
	for k := range policy.PolicyDefaults {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	imported := map[string]string{}
	for _, key := range keys {
		envName := "RELEASETRACKER_" + strings.ToUpper(strings.TrimPrefix(key, "system."))
		if key == policy.ForwardedAllowIPsKey {
			envName = "FORWARDED_ALLOW_IPS"
		}
		if saved[key] {
			continue
		}
		rawVal, exists := lookupEnv(envName)
		if !exists {
			continue
		}
		val := strings.TrimSpace(rawVal)
		switch key {
		case "system.online_restore", PreMigrationBackupKey:
			if val != "0" && val != "1" {
				return 0, fmt.Errorf("%s must be 0 or 1", envName)
			}
			if val == "1" {
				val = "true"
			} else {
				val = "false"
			}
		case policy.CORSOriginsKey, policy.ForwardedAllowIPsKey:
			val = strings.ReplaceAll(val, ",", "\n")
		}
		norm, err := policy.NormalizeSettingValue(key, val)
		if err != nil {
			return 0, err
		}
		imported[key] = norm
	}

	if !saved[observability.MetricsTokenSettingKey] {
		if legacyToken, exists := lookupEnv("RELEASETRACKER_METRICS_TOKEN"); exists {
			if len(legacyToken) >= observability.MinTokenLength {
				encoded, err := observability.EncodeToken(legacyToken)
				if err != nil {
					return 0, err
				}
				imported[observability.MetricsTokenSettingKey] = encoded
			} else {
				imported[observability.MetricsTokenSettingKey] = ""
			}
		}
	}

	ts := now.Format("2006-01-02T15:04:05.000000")
	toWrite := make(map[string]string, len(imported)+1)
	for k, v := range imported {
		toWrite[k] = v
	}
	toWrite[LegacyPolicyImportedKey] = "true"
	writeKeys := make([]string, 0, len(toWrite))
	for k := range toWrite {
		writeKeys = append(writeKeys, k)
	}
	sort.Strings(writeKeys)
	for _, k := range writeKeys {
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)", k, toWrite[k], ts); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(imported), nil
}

// ResetAdminPassword atomically replaces the stable administrator password, clears the reset-required marker,
// and revokes all existing sessions for that administrator.
func ResetAdminPassword(ctx context.Context, dataDir, newPassword string) (int64, error) {
	if newPassword == "" {
		return 0, errors.New("New administrator password must not be empty")
	}
	if newPassword == LegacyAdminPassword {
		return 0, errors.New("New administrator password must not be the legacy password 'admin'")
	}
	if err := identity.ValidateNewPassword(newPassword); err != nil {
		return 0, err
	}
	nextHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcryptCost)
	if errors.Is(err, bcrypt.ErrPasswordTooLong) {
		return 0, identity.ErrPasswordTooLong
	}
	if err != nil {
		return 0, err
	}

	dbPath := filepath.Join(dataDir, "releases.db")
	keysPath := filepath.Join(dataDir, "system-secrets.json")
	if !backup.IsRegularFile(dbPath) {
		return 0, fmt.Errorf("%s is missing", dbPath)
	}
	keysBytes, err := os.ReadFile(keysPath)
	if err != nil {
		return 0, err
	}
	if _, err := validateKeysBytes(keysBytes); err != nil {
		return 0, err
	}
	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return 0, err
	}
	rwURI := (&url.URL{Scheme: "file", Path: absDB, RawQuery: "mode=rw&_txlock=immediate&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", rwURI)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var adminID int64
	row := tx.QueryRowContext(ctx, `
		SELECT u.id
		FROM settings s
		JOIN users u ON u.id = CAST(s.value AS INTEGER)
		WHERE s.key = ? AND CAST(s.value AS INTEGER) > 0
	`, adminUserIDSettingKey)
	if err := row.Scan(&adminID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, errors.New("Stable administrator identity is not configured")
		}
		return 0, err
	}
	res, err := tx.ExecContext(ctx, "UPDATE users SET password_hash = ? WHERE id = ?", string(nextHash), adminID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n != 1 {
		return 0, errors.New("Stable administrator account is unavailable")
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key IN (?,?)", adminPasswordResetReqKey, adminSetupPendingKey); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", adminID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return adminID, nil
}

// AuditDatabase performs a read-only foreign key check (reporting up to 50 rows) and deployment relation audit.
func AuditDatabase(ctx context.Context, dbPath string) ([]ForeignKeyViolation, error) {
	if !backup.IsRegularFile(dbPath) {
		return nil, fmt.Errorf("%s is missing", dbPath)
	}
	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	roURI := (&url.URL{Scheme: "file", Path: absDB, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", roURI)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return nil, err
	}
	var violations []ForeignKeyViolation
	for rows.Next() {
		if len(violations) >= auditMaxForeignKeyReports {
			break
		}
		var v ForeignKeyViolation
		if err := rows.Scan(&v.Table, &v.RowID, &v.Parent, &v.Key); err != nil {
			rows.Close()
			return violations, err
		}
		violations = append(violations, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return violations, err
	}
	if err := ValidateRelations(ctx, db); err != nil {
		return violations, err
	}
	return violations, nil
}

// PruneOrphansDryRun backs up dbPath read-only to a temporary copy and previews orphan repairs without touching live data.
func PruneOrphansDryRun(ctx context.Context, dbPath string) (map[string]int64, error) {
	if !backup.IsRegularFile(dbPath) {
		return nil, fmt.Errorf("%s is missing", dbPath)
	}
	tmpDir, err := os.MkdirTemp("", "rt-prune-dry-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)

	copyPath := filepath.Join(tmpDir, "copy.db")
	if err := sqliteOnlineBackup(ctx, dbPath, copyPath, 120*time.Second); err != nil {
		return nil, err
	}
	absCopy, err := filepath.Abs(copyPath)
	if err != nil {
		return nil, err
	}
	rwURI := (&url.URL{Scheme: "file", Path: absCopy, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}).String()
	copyDB, err := sql.Open("sqlite", rwURI)
	if err != nil {
		return nil, err
	}
	defer copyDB.Close()
	return PruneOrphans(ctx, copyDB)
}

// PruneOrphansOffline creates an unmodified database/key safety backup before pruning historical orphans atomically.
func PruneOrphansOffline(ctx context.Context, dataDir string, now func() time.Time) (string, map[string]int64, error) {
	dbPath := filepath.Join(dataDir, "releases.db")
	keysPath := filepath.Join(dataDir, "system-secrets.json")
	if !backup.IsRegularFile(dbPath) {
		return "", nil, fmt.Errorf("%s is missing", dbPath)
	}
	keysBytes, err := os.ReadFile(keysPath)
	if err != nil {
		return "", nil, err
	}
	if _, err := validateKeysBytes(keysBytes); err != nil {
		return "", nil, err
	}
	archive, err := CreateArchive(ctx, dbPath, keysBytes, filepath.Join(dataDir, "backups"), CreateArchiveOptions{
		Reason:       "pre_orphan_cleanup",
		PruneHistory: false,
		Now:          now,
	})
	if err != nil {
		return "", nil, err
	}

	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return archive, nil, err
	}
	rwURI := (&url.URL{Scheme: "file", Path: absDB, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", rwURI)
	if err != nil {
		return archive, nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	if _, err := db.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return archive, nil, err
	}
	counts, err := PruneOrphans(ctx, db)
	if err != nil {
		_, _ = db.ExecContext(context.Background(), "ROLLBACK")
		return archive, nil, err
	}
	if err := ValidateRelations(ctx, db); err != nil {
		_, _ = db.ExecContext(context.Background(), "ROLLBACK")
		return archive, nil, err
	}
	if _, err := db.ExecContext(ctx, "COMMIT"); err != nil {
		_, _ = db.ExecContext(context.Background(), "ROLLBACK")
		return archive, nil, err
	}
	return archive, counts, nil
}

// AcknowledgeRestore deletes the restore.review_required marker while leaving revoked tasks/approvals untouched.
func AcknowledgeRestore(ctx context.Context, dbPath string) error {
	if !backup.IsRegularFile(dbPath) {
		return fmt.Errorf("%s is missing", dbPath)
	}
	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return err
	}
	rwURI := (&url.URL{Scheme: "file", Path: absDB, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", rwURI)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", backup.ReviewSettingKey); err != nil {
		return err
	}
	return nil
}
