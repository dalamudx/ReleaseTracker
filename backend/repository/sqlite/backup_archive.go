package sqlite

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dalamudx/ReleaseTracker/backend/dbmate"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/backup"
	msqlite "modernc.org/sqlite"
)

var backupMembers = []string{"manifest.json", "releases.db", "system-secrets.json"}

// historyOrphanTables matches 1.1.19 database_orphans.HISTORY_TABLES exactly.
var historyOrphanTables = []string{
	"aggregate_tracker_sources",
	"canonical_release_observations",
	"canonical_releases",
	"executor_desired_state",
	"executor_run_history",
	"executor_service_bindings",
	"executor_snapshots",
	"executor_status",
	"repository_webhooks",
	"source_current_candidates",
	"source_fetch_runs",
	"source_inventory_scans",
	"source_refresh_requests",
	"source_release_alias_run_observations",
	"source_release_aliases",
	"source_release_history",
	"source_release_observations",
	"source_release_run_observations",
	"ssh_compose_ownership",
	"tracker_channel_selections",
	"tracker_current_releases",
	"tracker_release_history",
	"tracker_release_history_sources",
	"tracker_release_history_tombstones",
	"webhook_deliveries",
}

var (
	errNewerBackup = errors.New("backup requires a newer ReleaseTracker version")
	errMigration   = errors.New("backup database migration failed")
)

func archiveErrorCode(err error, fallback string) string {
	switch {
	case errors.Is(err, errNewerBackup):
		return "backup_newer_version"
	case errors.Is(err, errMigration):
		return "backup_migration_failed"
	default:
		return fallback
	}
}

func quoteIdent(ident string) string {
	return "\"" + strings.ReplaceAll(ident, "\"", "\"\"") + "\""
}

func dbMigrationVersions(ctx context.Context, db *sql.DB) ([]string, error) {
	var exists int
	err := db.QueryRowContext(ctx, "SELECT 1 FROM sqlite_master WHERE type='table' AND name='schema_migrations'").Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// PruneOrphans repairs known deleted-parent rows in a copy or offline DB using schema FK rules.
func PruneOrphans(ctx context.Context, db *sql.DB) (map[string]int64, error) {
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		return nil, err
	}
	tables := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		tables[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	type rule struct {
		table string
		stmt  string
	}
	var rules []rule
	for _, table := range historyOrphanTables {
		if !tables[table] {
			continue
		}
		fkRows, err := db.QueryContext(ctx, "PRAGMA foreign_key_list("+quoteIdent(table)+")")
		if err != nil {
			return nil, err
		}
		for fkRows.Next() {
			var id, seq int
			var parent, col, parentCol, onUpdate, onDelete, match string
			if err := fkRows.Scan(&id, &seq, &parent, &col, &parentCol, &onUpdate, &onDelete, &match); err != nil {
				fkRows.Close()
				return nil, err
			}
			if !tables[parent] || (onDelete != "CASCADE" && onDelete != "SET NULL") {
				continue
			}
			cond := fmt.Sprintf("%s IS NOT NULL AND NOT EXISTS (SELECT 1 FROM %s p WHERE p.%s = %s.%s)",
				quoteIdent(col), quoteIdent(parent), quoteIdent(parentCol), quoteIdent(table), quoteIdent(col))
			var stmt string
			if onDelete == "CASCADE" {
				stmt = fmt.Sprintf("DELETE FROM %s WHERE %s", quoteIdent(table), cond)
			} else {
				stmt = fmt.Sprintf("UPDATE %s SET %s=NULL WHERE %s", quoteIdent(table), quoteIdent(col), cond)
			}
			rules = append(rules, rule{table: table, stmt: stmt})
		}
		fkRows.Close()
		if err := fkRows.Err(); err != nil {
			return nil, err
		}
	}

	counts := map[string]int64{}
	for {
		var changed int64
		for _, r := range rules {
			res, err := db.ExecContext(ctx, r.stmt)
			if err != nil {
				return nil, err
			}
			n, _ := res.RowsAffected()
			if n > 0 {
				counts[r.table] += n
				changed += n
			}
		}
		if changed == 0 {
			return counts, nil
		}
	}
}

// ValidateRelations enforces PRAGMA foreign_key_check and deployment_observations consistency.
func ValidateRelations(ctx context.Context, db *sql.DB) error {
	var fkTable string
	err := db.QueryRowContext(ctx, "PRAGMA foreign_key_check").Scan(&fkTable, new(sql.NullInt64), new(sql.NullString), new(sql.NullInt64))
	if err == nil {
		return errors.New("Backup database foreign key check failed")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		return err
	}
	tables := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		tables[n] = true
	}
	rows.Close()
	if !tables["deployment_observations"] || !tables["tasks"] || !tables["executor_run_history"] {
		return nil
	}
	var bad int
	err = db.QueryRowContext(ctx, `
		SELECT 1 FROM deployment_observations o
		LEFT JOIN tasks t ON t.id=o.task_id
		LEFT JOIN executor_run_history h ON h.id=o.run_id
		WHERE t.id IS NULL OR h.id IS NULL OR h.executor_id!=o.executor_id
		OR (o.state IN ('waiting','finalizing') AND t.state!='running') LIMIT 1
	`).Scan(&bad)
	if err == nil {
		return errors.New("Backup deployment observation relations are inconsistent")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

// QuarantineRestoredIntents revokes old execution authorizations and outbox intents in a restored copy.
func QuarantineRestoredIntents(ctx context.Context, db *sql.DB, now time.Time) error {
	ts := epoch(now)
	finishedISO := now.Local().Format("2006-01-02T15:04:05")
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmts := []struct {
		query string
		args  []any
	}{
		{
			query: `UPDATE tasks SET state='cancelled',approval_pending=0,owner=NULL,
				lease_until=NULL,error_code='restore_review_required',message='Intent revoked after backup restore',updated_at=?
				WHERE kind IN ('deploy','recover') AND state IN ('queued','retry_wait','running','needs_attention')`,
			args: []any{ts},
		},
		{
			query: "UPDATE deployment_plans SET state='cancelled' WHERE state IN ('pending','approved','blocked')",
		},
		{
			query: "UPDATE deployment_observations SET state='completed',outcome='superseded' WHERE state!='completed'",
		},
		{
			query: "UPDATE executor_run_history SET status='failed',finished_at=?,message='Observation revoked after backup restore' WHERE status IN ('queued','running','health_checking')",
			args:  []any{finishedISO},
		},
		{
			query: "UPDATE task_attempts SET state='interrupted',finished_at=?,error_code='restore_review_required' WHERE finished_at IS NULL AND task_id IN (SELECT id FROM tasks WHERE kind IN ('deploy','recover'))",
			args:  []any{ts},
		},
		{
			query: "DELETE FROM executor_snapshot_claims",
		},
		{
			query: `UPDATE executor_desired_state SET pending=0,next_eligible_at=NULL,
				claimed_by=NULL,claimed_at=NULL,claim_until=NULL,
				last_completed_revision=desired_state_revision,updated_at=datetime('now')`,
		},
		{
			query: "UPDATE executor_notification_intents SET status='expanded',expanded_at=? WHERE status='pending'",
			args:  []any{ts},
		},
		{
			query: "UPDATE deployment_admission_events SET expanded_at=? WHERE expanded_at IS NULL",
			args:  []any{ts},
		},
		{
			query: "UPDATE source_refresh_requests SET state='ignored',reason='restore_review_required',lease_until=NULL WHERE state IN ('pending','deferred','running')",
		},
		{
			query: "UPDATE release_notification_outbox SET status='discarded' WHERE status IN ('pending','sending')",
		},
		{
			query: "UPDATE executor_notification_outbox SET status='discarded' WHERE status IN ('pending','sending')",
		},
		{
			query: "UPDATE deployment_admission_notification_outbox SET status='discarded' WHERE status IN ('pending','sending')",
		},
	}
	for _, s := range stmts {
		if _, err := tx.ExecContext(ctx, s.query, s.args...); err != nil {
			return err
		}
	}
	reviewJSON, _ := json.Marshal(map[string]float64{"restored_at": ts})
	if _, err := tx.ExecContext(ctx,
		"INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES (?,?,datetime('now'))",
		backup.ReviewSettingKey, string(reviewJSON),
	); err != nil {
		return err
	}
	return tx.Commit()
}

func validateKeysBytes(raw []byte) (keyFileMaterial, error) {
	if len(raw) > backup.MaxKeyBytes {
		return keyFileMaterial{}, errors.New("Invalid key file size")
	}
	if !utf8.Valid(raw) {
		return keyFileMaterial{}, errors.New("Invalid key file")
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return keyFileMaterial{}, errors.New("Invalid key file")
	}
	jwtRaw, ok := payload["jwt_secret"].(string)
	if !ok {
		return keyFileMaterial{}, errors.New("Invalid key file")
	}
	jwt, err := validateJWTSecret(jwtRaw)
	if err != nil {
		return keyFileMaterial{}, err
	}
	encRaw, ok := payload["encryption_key"].(string)
	if !ok {
		return keyFileMaterial{}, errors.New("Invalid key file")
	}
	encKey, encNorm, err := parseFernetKey(encRaw)
	if err != nil {
		return keyFileMaterial{}, err
	}
	if pv, exists := payload["pending_encryption_key"]; exists && pv != nil {
		if ps, ok := pv.(string); !ok || strings.TrimSpace(ps) != "" {
			return keyFileMaterial{}, errors.New("Finish pending encryption key rotation before taking a backup")
		}
	}
	return keyFileMaterial{
		jwtSecret:        jwt,
		encryptionKeyStr: encNorm,
		encryptionKey:    encKey,
		rawPayload:       payload,
	}, nil
}

type CreateArchiveOptions struct {
	Reason       string
	PruneHistory bool
	Now          func() time.Time
	BackupLimit  time.Duration
}

func randomHex8() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// CreateArchive performs an online SQLite backup, optional orphan pruning on the copy, and writes a verified-ready ZIP.
func CreateArchive(ctx context.Context, dbPath string, keyBytes []byte, destDir string, opts CreateArchiveOptions) (string, error) {
	if opts.Reason == "" {
		opts.Reason = "manual_or_scheduled"
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	limit := opts.BackupLimit
	if limit <= 0 {
		limit = 120 * time.Second
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return "", err
	}
	_ = os.Chmod(destDir, 0o700)

	now := nowFn()
	name := fmt.Sprintf("releasetracker-%d-%s.zip", now.UnixNano(), randomHex8())
	tmpDir, err := os.MkdirTemp(destDir, ".backup-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)

	dstDBPath := filepath.Join(tmpDir, "releases.db")
	if err := sqliteOnlineBackup(ctx, dbPath, dstDBPath, limit); err != nil {
		return "", err
	}

	var migrations []string
	var pruned map[string]int64
	if err := func() error {
		dstURI := (&url.URL{Scheme: "file", Path: dstDBPath, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}).String()
		dstDB, err := sql.Open("sqlite", dstURI)
		if err != nil {
			return err
		}
		defer dstDB.Close()

		var qc string
		if err := dstDB.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&qc); err != nil || qc != "ok" {
			return fmt.Errorf("Database integrity check failed (result=%q): %w", qc, err)
		}
		if opts.PruneHistory {
			pruned, err = PruneOrphans(ctx, dstDB)
			if err != nil {
				return err
			}
		} else {
			pruned = map[string]int64{}
		}
		migrations, err = dbMigrationVersions(ctx, dstDB)
		if err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return "", err
	}

	if err := os.Chmod(dstDBPath, 0o600); err != nil {
		return "", err
	}
	st, err := os.Stat(dstDBPath)
	if err != nil {
		return "", err
	}
	if st.Size() > backup.MaxDatabaseBytes {
		return "", errors.New("Database exceeds backup size limit")
	}

	keysOut := filepath.Join(tmpDir, "system-secrets.json")
	if err := os.WriteFile(keysOut, keyBytes, 0o600); err != nil {
		return "", err
	}
	_ = os.Chmod(keysOut, 0o600)

	dbHash, err := backup.SHA256File(dstDBPath)
	if err != nil {
		return "", err
	}
	keyHash, err := backup.SHA256File(keysOut)
	if err != nil {
		return "", err
	}
	if pruned == nil {
		pruned = map[string]int64{}
	}
	manifest := backup.Manifest{
		Format:        backup.Format,
		Version:       backup.AppVersion,
		CreatedAt:     epoch(nowFn()),
		Migrations:    migrations,
		Reason:        opts.Reason,
		PrunedOrphans: pruned,
		SHA256: map[string]string{
			"releases.db":         dbHash,
			"system-secrets.json": keyHash,
		},
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	manifestOut := filepath.Join(tmpDir, "manifest.json")
	if err := os.WriteFile(manifestOut, manifestBytes, 0o600); err != nil {
		return "", err
	}

	archiveTmp := filepath.Join(tmpDir, "archive.zip")
	if err := writeBackupZip(archiveTmp, tmpDir); err != nil {
		return "", err
	}
	finalPath := filepath.Join(destDir, name)
	if err := os.Rename(archiveTmp, finalPath); err != nil {
		return "", err
	}
	if err := backup.SyncDir(destDir); err != nil {
		return "", err
	}
	return finalPath, nil
}

func sqliteOnlineBackup(ctx context.Context, srcPath, dstPath string, limit time.Duration) error {
	absSrc, err := filepath.Abs(srcPath)
	if err != nil {
		return err
	}
	absDst, err := filepath.Abs(dstPath)
	if err != nil {
		return err
	}
	srcURI := (&url.URL{Scheme: "file", Path: absSrc, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String()
	dstURI := (&url.URL{Scheme: "file", Path: absDst}).String()
	srcDB, err := sql.Open("sqlite", srcURI)
	if err != nil {
		return err
	}
	defer srcDB.Close()

	conn, err := srcDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	deadline := time.Now().Add(limit)
	return conn.Raw(func(raw any) error {
		b, err := raw.(interface {
			NewBackup(string) (*msqlite.Backup, error)
		}).NewBackup(dstURI)
		if err != nil {
			return err
		}
		var stepErr error
		for {
			if ctx.Err() != nil {
				stepErr = ctx.Err()
				break
			}
			if time.Now().After(deadline) {
				stepErr = errors.New("Database backup exceeded 120 seconds")
				break
			}
			more, err := b.Step(256)
			if err != nil {
				stepErr = err
				break
			}
			if !more {
				break
			}
		}
		finishErr := b.Finish()
		return errors.Join(stepErr, finishErr)
	})
}

func writeBackupZip(archivePath, rootDir string) error {
	f, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	for _, member := range backupMembers {
		memberPath := filepath.Join(rootDir, member)
		info, err := os.Stat(memberPath)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
		hdr.Name = member
		hdr.Method = zip.Deflate
		hdr.SetMode(0o600)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
		in, err := os.Open(memberPath)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
		_, copyErr := io.Copy(w, in)
		closeErr := in.Close()
		if copyErr != nil || closeErr != nil {
			_ = zw.Close()
			_ = f.Close()
			return errors.Join(copyErr, closeErr)
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// ValidateArchive extracts and strictly validates a backup archive into a private staging directory.
func ValidateArchive(ctx context.Context, archivePath, stagingDir string) (backup.Manifest, error) {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return backup.Manifest{}, fmt.Errorf("Invalid backup archive: %w", err)
	}
	defer zr.Close()

	if len(zr.File) != len(backupMembers) {
		return backup.Manifest{}, errors.New("Invalid backup members")
	}
	seen := map[string]bool{}
	for _, entry := range zr.File {
		i := slices.Index(backupMembers, entry.Name)
		if i < 0 || seen[entry.Name] {
			return backup.Manifest{}, errors.New("Invalid backup members")
		}
		member := backupMembers[i]
		seen[member] = true
		limit := int64(backup.MaxKeyBytes)
		if member == "releases.db" {
			limit = backup.MaxDatabaseBytes
		}
		unixMode := entry.ExternalAttrs >> 16
		fileType := unixMode & 0o170000
		if entry.UncompressedSize64 > uint64(limit) || (fileType != 0 && fileType != 0o100000) || entry.Mode()&os.ModeSymlink != 0 || entry.FileInfo().IsDir() {
			return backup.Manifest{}, errors.New("Invalid backup member size or type")
		}
		rc, err := entry.Open()
		if err != nil {
			return backup.Manifest{}, err
		}
		outPath := filepath.Join(stagingDir, member)
		out, err := os.OpenFile(outPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			_ = rc.Close()
			return backup.Manifest{}, err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, limit+1))
		closeRC := rc.Close()
		closeOut := out.Close()
		if copyErr != nil || closeRC != nil || closeOut != nil {
			return backup.Manifest{}, errors.Join(copyErr, closeRC, closeOut)
		}
		if n > limit {
			return backup.Manifest{}, errors.New("Invalid backup member size or type")
		}
		_ = os.Chmod(outPath, 0o600)
	}

	manifestRaw, err := os.ReadFile(filepath.Join(stagingDir, "manifest.json"))
	if err != nil {
		return backup.Manifest{}, err
	}
	var manifestMap map[string]any
	if err := json.Unmarshal(manifestRaw, &manifestMap); err != nil || manifestMap == nil {
		return backup.Manifest{}, errors.New("Unsupported backup format")
	}
	var manifest backup.Manifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil || manifest.Format != backup.Format {
		return backup.Manifest{}, errors.New("Unsupported backup format")
	}
	if manifest.SHA256 == nil {
		return backup.Manifest{}, errors.New("Invalid backup checksums")
	}
	for _, member := range []string{"releases.db", "system-secrets.json"} {
		got, err := backup.SHA256File(filepath.Join(stagingDir, member))
		if err != nil {
			return backup.Manifest{}, err
		}
		if manifest.SHA256[member] != got {
			return backup.Manifest{}, errors.New("Backup checksum mismatch")
		}
	}

	keyRaw, err := os.ReadFile(filepath.Join(stagingDir, "system-secrets.json"))
	if err != nil {
		return backup.Manifest{}, err
	}
	mat, err := validateKeysBytes(keyRaw)
	if err != nil {
		return backup.Manifest{}, err
	}

	compatibility := manifest.Info().Compatibility
	switch compatibility {
	case backup.Newer:
		return backup.Manifest{}, errNewerBackup
	case backup.Incompatible:
		return backup.Manifest{}, errors.New("Unsupported archive version or migration sequence")
	}
	dbPath := filepath.Join(stagingDir, "releases.db")
	upgrade := compatibility == backup.Upgrade
	if err := validateBackupDatabase(ctx, dbPath, manifest.Migrations, mat, upgrade); err != nil {
		return backup.Manifest{}, err
	}
	if upgrade {
		if err := dbmate.UpgradeCopy(ctx, stagingDir); err != nil {
			return backup.Manifest{}, fmt.Errorf("%w: %w", errMigration, err)
		}
		if err := validateBackupDatabase(ctx, dbPath, dbmate.Versions(), mat, false); err != nil {
			return backup.Manifest{}, fmt.Errorf("%w: %w", errMigration, err)
		}
	}
	// Keep the manifest and fingerprint bound to the original archive, not the upgraded copy.
	return manifest, nil
}

func validateBackupDatabase(ctx context.Context, path string, expected []string, mat keyFileMaterial, beforeUpgrade bool) error {
	uri := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return err
	}
	defer db.Close()
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		return errors.New("Backup database integrity check failed")
	}
	versions, err := dbMigrationVersions(ctx, db)
	if err != nil {
		return err
	}
	if !slices.Equal(versions, expected) {
		return errors.New("Backup database migration ledger mismatch")
	}
	if beforeUpgrade {
		// Historical schemas may not have all tables used by the current key inventory.
		return ValidateRelations(ctx, db)
	}
	if err := checkLayoutAndRelations(ctx, db, currentLayout); err != nil {
		return err
	}
	_, undecryptable, err := (&Queue{db: db}).encryptionInventoryWithKey(ctx, mat.encryptionKey)
	if err != nil {
		return err
	}
	if undecryptable > 0 {
		return errors.New("Backup keys cannot decrypt stored credentials or snapshots")
	}
	return checkPairMode(ctx, db, mat.encryptionKey, false)
}

// VerifyArchive validates a ZIP archive in a private sibling temp directory.
func VerifyArchive(ctx context.Context, archivePath string) error {
	tmpDir, err := os.MkdirTemp(filepath.Dir(archivePath), ".verify-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)
	_, err = ValidateArchive(ctx, archivePath, tmpDir)
	return err
}

func createVerifiedArchive(ctx context.Context, dbPath string, keyBytes []byte, destDir string, nowFn func() time.Time) (string, error) {
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return "", err
	}
	_ = os.Chmod(destDir, 0o700)
	tmpDir, err := os.MkdirTemp(destDir, ".unverified-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)

	archivePath, err := CreateArchive(ctx, dbPath, keyBytes, tmpDir, CreateArchiveOptions{
		Reason:       "manual_or_scheduled",
		PruneHistory: true,
		Now:          nowFn,
	})
	if err != nil {
		return "", err
	}
	if err := VerifyArchive(ctx, archivePath); err != nil {
		return "", err
	}
	result := filepath.Join(destDir, filepath.Base(archivePath))
	if err := os.Rename(archivePath, result); err != nil {
		return "", err
	}
	if err := backup.SyncDir(destDir); err != nil {
		return "", err
	}
	return result, nil
}

// PendingMigrations lists migration versions present in migrationsDir not yet applied to dbPath.
func PendingMigrations(ctx context.Context, dbPath, migrationsDir string) ([]string, error) {
	entries, err := os.ReadDir(migrationsDir)
	if err != nil {
		return nil, err
	}
	available := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		prefix, _, _ := strings.Cut(e.Name(), "_")
		if prefix != "" && isAllDigits(prefix) {
			available[prefix] = true
		}
	}
	if !backup.IsRegularFile(dbPath) {
		return []string{}, nil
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
	appliedList, err := dbMigrationVersions(ctx, db)
	if err != nil {
		return nil, err
	}
	applied := map[string]bool{}
	for _, v := range appliedList {
		applied[v] = true
	}
	pending := []string{}
	for v := range available {
		if !applied[v] {
			pending = append(pending, v)
		}
	}
	sort.Strings(pending)
	return pending, nil
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

// PreMigrationBackup takes a paired safety archive before pending dbmate migrations run.
func PreMigrationBackup(ctx context.Context, dbPath, keysPath, destDir, migrationsDir string) (string, error) {
	pending, err := PendingMigrations(ctx, dbPath, migrationsDir)
	if err != nil || len(pending) == 0 {
		return "", err
	}
	if !backup.IsRegularFile(keysPath) {
		return "", errors.New("Database exists but system-secrets.json is missing; refusing to migrate")
	}
	keyBytes, err := os.ReadFile(keysPath)
	if err != nil {
		return "", err
	}
	if _, err := validateKeysBytes(keyBytes); err != nil {
		return "", err
	}
	pruneHistory := !slices.Contains(pending, "20261012000001")
	return CreateArchive(ctx, dbPath, keyBytes, destDir, CreateArchiveOptions{
		Reason:       "pre_migration",
		PruneHistory: pruneHistory,
	})
}

// RestoreToNewDirectory validates an archive, quarantines restored intents/sessions, and writes a fresh data dir.
func RestoreToNewDirectory(ctx context.Context, archivePath, destDir string, now time.Time) (backup.Manifest, error) {
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return backup.Manifest{}, err
	}
	if _, err := os.Lstat(absDest); err == nil {
		return backup.Manifest{}, errors.New("Restore destination must not exist")
	}
	parent := filepath.Dir(absDest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return backup.Manifest{}, err
	}
	tmpDir, err := os.MkdirTemp(parent, ".restore-*")
	if err != nil {
		return backup.Manifest{}, err
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)

	manifest, err := ValidateArchive(ctx, archivePath, tmpDir)
	if err != nil {
		return backup.Manifest{}, err
	}

	restoredDBPath := filepath.Join(tmpDir, "releases.db")
	rwURI := (&url.URL{Scheme: "file", Path: restoredDBPath, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", rwURI)
	if err != nil {
		return backup.Manifest{}, err
	}
	quarantineErr := func() error {
		defer db.Close()
		if _, err := db.ExecContext(ctx, "DELETE FROM sessions"); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, "DELETE FROM oauth_states"); err != nil {
			return err
		}
		return QuarantineRestoredIntents(ctx, db, now)
	}()
	if quarantineErr != nil {
		return backup.Manifest{}, quarantineErr
	}

	for _, member := range backupMembers {
		f, err := os.Open(filepath.Join(tmpDir, member))
		if err != nil {
			return backup.Manifest{}, err
		}
		syncErr := f.Sync()
		closeErr := f.Close()
		if syncErr != nil || closeErr != nil {
			return backup.Manifest{}, errors.Join(syncErr, closeErr)
		}
	}

	// Exclusive mkdir reservation prevents concurrent silent overwrites.
	if err := os.Mkdir(absDest, 0o700); err != nil {
		return backup.Manifest{}, err
	}
	if err := func() error {
		for _, member := range backupMembers {
			if err := os.Rename(filepath.Join(tmpDir, member), filepath.Join(absDest, member)); err != nil {
				return err
			}
		}
		if err := backup.SyncDir(absDest); err != nil {
			return err
		}
		return backup.SyncDir(parent)
	}(); err != nil {
		_ = os.RemoveAll(absDest)
		return backup.Manifest{}, err
	}
	return manifest, nil
}
