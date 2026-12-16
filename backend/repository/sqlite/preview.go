// Package sqlite opens a frozen 1.1.19 handoff copy, never a live writer's files.
package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/dbmate"
	_ "modernc.org/sqlite"
)

var (
	errFiles   = errors.New("preview_files_unavailable")
	errMutable = errors.New("preview_copy_not_frozen")
	errSchema  = errors.New("preview_schema_unsupported")

	errRelations = errors.New("preview_relations_invalid")
	errMerge     = errors.New("preview_history_merge_invalid")
	errKeys      = errors.New("preview_keys_invalid")
	errPair      = errors.New("preview_key_pair_unverified")
)

// Only direct opens of legacy databases need the historical layout identifiers.
const baselineVersions = "20000101000001 20260508152003 20260508153215 20260513000001 20260517000001 20260808000001 20260809000001 20260906000001 20260916000001 20260916000002 20260918000001 20260919000001 20260919000002 20260920000001 20260920000002 20260920000003 20260920000004 20260921000001 20260922000001 20260922000002 20260922000003 20261001000001 20261002000001 20261002000002 20261012000001 20261012000002"
const indexedVersions = baselineVersions + " 20261020000001"
const runNowVersions = indexedVersions + " 20261021000001"

const currentLayout = "fc467567076185bbeba24e43effbf0d0714e2dd3bf0b94ef563579483669205d"

var currentVersions = strings.Join(dbmate.Versions(), " ")

//go:embed baseline_layout.sql
var layoutSQL string

//go:embed invalid_history_merges.sql
var invalidHistoryMergesSQL string

func supportedLayout(ctx context.Context, db *sql.DB, want string) bool {
	rows, err := db.QueryContext(ctx, layoutSQL)
	if err != nil {
		return false
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var row string
		if rows.Scan(&row) != nil {
			return false
		}
		h.Write([]byte(row + "\n"))
	}
	return rows.Err() == nil && hex.EncodeToString(h.Sum(nil)) == want
}

type Preview struct {
	db                   *sql.DB
	jwtSecret            string
	logLevel             string
	legacy               bool
	archivedEnvironments bool
	archivedType         bool
	now                  func() time.Time
	dir                  string
	files                [2]os.FileInfo
}

func (p *Preview) Close() error { return p.db.Close() }

// LogLevel comes from the immutable handoff snapshot; do not poll or mutate its settings.
func (p *Preview) LogLevel() string { return p.logLevel }

// PreflightCode admits only fixed public diagnostics, never driver messages or file names.
func PreflightCode(err error) string {
	for _, code := range []error{errFiles, errMutable, errSchema, errRelations, errKeys, errPair} {
		if errors.Is(err, code) {
			return code.Error()
		}
	}
	return "preview_unavailable"
}

// immutable=1 ignores a WAL. Refuse sidecars rather than serving stale data or creating SHM.
func (p *Preview) checkFiles() error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_, err := os.Lstat(filepath.Join(p.dir, "releases.db"+suffix))
		if !errors.Is(err, os.ErrNotExist) {
			return errMutable
		}
	}
	for i, name := range []string{"releases.db", "system-secrets.json"} {
		info, err := os.Lstat(filepath.Join(p.dir, name))
		if err != nil || !info.Mode().IsRegular() {
			return errFiles
		}
		if old := p.files[i]; old != nil && (!os.SameFile(old, info) || old.Size() != info.Size() || !old.ModTime().Equal(info.ModTime())) {
			return errMutable
		}
		if p.files[i] == nil {
			p.files[i] = info
		}
	}
	return nil
}

func (p *Preview) Ready(ctx context.Context) error {
	if err := p.checkFiles(); err != nil {
		return err
	}
	var one int
	if err := p.db.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		return errFiles
	}
	return nil
}

func checkBaseline(ctx context.Context, db *sql.DB) error {
	var legacy bool
	return checkSchema(ctx, db, &legacy)
}

func checkSchema(ctx context.Context, db *sql.DB, legacy *bool) error {
	var versions, integrity string
	if err := db.QueryRowContext(ctx, `SELECT group_concat(version,' ') FROM (SELECT version FROM schema_migrations ORDER BY version)`).Scan(&versions); err != nil {
		return errSchema
	}
	var layout string
	switch versions {
	case baselineVersions, indexedVersions:
		layout = "05e67f9694022ecdf5a58ba2e5083373d4a09fb6722e8a9708f0f13919346901"
	case runNowVersions:
		layout = "a2cfd71430adcdf9df904980f09c39edeaf9354a266a19cbf4c3b735ef0e74a5"
	case runNowVersions + " 20261022000001":
		layout = "8cd427fd3fe874c675a4eb41f621262a60deebc0455c2d713237f728c784038d"
	case runNowVersions + " 20261022000001 20261023000001":
		layout = "6298d08ec490ea2fb9b299987bdad508902032f63eb3bb46839496b602084ada"
	case runNowVersions + " 20261022000001 20261023000001 20261024000001":
		layout = "2693df7fe86b1369d7f18279d9928f7ed68b92b5f37cf036825d9870fc76cf21"
	case currentVersions:
		layout = currentLayout
	default:
		return errSchema
	}
	*legacy = versions == baselineVersions || versions == indexedVersions
	if err := db.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&integrity); err != nil || integrity != "ok" {
		return errRelations
	}
	return checkLayoutAndRelations(ctx, db, layout)
}

func checkLayoutAndRelations(ctx context.Context, db *sql.DB, layout string) error {
	if !supportedLayout(ctx, db, layout) {
		return errSchema
	}
	var broken bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check) OR EXISTS(
 SELECT 1 FROM deployment_observations o LEFT JOIN tasks t ON o.task_id=t.id LEFT JOIN executor_run_history h ON o.run_id=h.id
 WHERE t.id IS NULL OR h.id IS NULL OR h.executor_id!=o.executor_id OR (o.state IN ('waiting','finalizing') AND t.state!='running'))`).Scan(&broken); err != nil || broken {
		return errRelations
	}

	// A cycle passes foreign_key_check but has no visible, same-tracker root.
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(`+invalidHistoryMergesSQL+`)`).Scan(&broken); err != nil || broken {
		return errMerge
	}
	return nil
}
func OpenPreview(ctx context.Context, dir string) (*Preview, error) {
	p := &Preview{dir: dir}
	if err := p.checkFiles(); err != nil {
		return nil, err
	}
	key, jwt, err := readKey(filepath.Join(dir, "system-secrets.json"))
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db"), RawQuery: "mode=ro&immutable=1&_pragma=query_only(1)&_pragma=foreign_keys(1)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, errFiles
	}
	p.db = db
	db.SetMaxOpenConns(1)
	ok := false
	defer func() {
		if !ok {
			db.Close()
		}
	}()
	if err = checkSchema(ctx, db, &p.legacy); err != nil {
		return nil, err
	}
	if p.archivedEnvironments, err = archivedEnvironmentNames(ctx, db); err != nil {
		return nil, errSchema
	}
	if err = db.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM schema_migrations WHERE version='20261025000001')`).Scan(&p.archivedType); err != nil {
		return nil, errSchema
	}
	if err = checkInventory(ctx, db, key, true, p.archivedEnvironments); err != nil {
		return nil, err
	}
	p.jwtSecret = jwt
	if err = p.Ready(ctx); err != nil {
		return nil, err
	}
	if err = db.QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM settings WHERE key='system.log_level'),'INFO')`).Scan(&p.logLevel); err != nil {
		return nil, errSchema
	}
	ok = true
	return p, nil
}

// The retired path override must not redirect or silently select another instance.
func LegacyPathConflicts(dir, override string) bool {
	override = strings.TrimSpace(override)
	if override == "" {
		return false
	}
	absolute, err := filepath.Abs(override)
	return err != nil || absolute != filepath.Join(dir, "releases.db")
}
