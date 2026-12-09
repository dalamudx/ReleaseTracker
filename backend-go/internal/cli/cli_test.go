package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/backup"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/observability"
	"github.com/fernet/fernet-go"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

func buildMigratedFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "releases.db")
	migDir := filepath.Join("..", "..", "..", "backend", "dbmate", "migrations")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: dbPath}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE schema_migrations (version VARCHAR(128) PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(migDir, name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		upStart := strings.Index(text, "-- migrate:up")
		if upStart < 0 {
			continue
		}
		up := text[upStart:]
		if nl := strings.IndexByte(up, '\n'); nl >= 0 {
			up = up[nl+1:]
		}
		if down := strings.Index(up, "-- migrate:down"); down >= 0 {
			up = up[:down]
		}
		if _, err := db.Exec(up); err != nil {
			t.Fatalf("apply migration %s: %v", name, err)
		}
		ver, _, _ := strings.Cut(name, "_")
		if _, err := db.Exec("INSERT INTO schema_migrations(version) VALUES (?)", ver); err != nil {
			t.Fatal(err)
		}
	}
	var fk fernet.Key
	if err := fk.Generate(); err != nil {
		t.Fatal(err)
	}
	secretsJSON, _ := json.Marshal(map[string]string{
		"jwt_secret":     "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"encryption_key": fk.Encode(),
	})
	if err := os.WriteFile(filepath.Join(dir, "system-secrets.json"), secretsJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, migDir
}

func runCLI(ctx context.Context, args []string, cfg Config) (int, string, string) {
	var out, errBuf bytes.Buffer
	cfg.Stdout = &out
	cfg.Stderr = &errBuf
	code := Run(ctx, args, cfg)
	return code, out.String(), errBuf.String()
}

func envMap(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestCLIServeMigrateAndMigrateAndServeOrderAndFailureGuards(t *testing.T) {
	dir, migDir := buildMigratedFixture(t)
	ctx := t.Context()

	// Usage exit code 2 for empty / unknown / extra args.
	if code, _, _ := runCLI(ctx, nil, Config{DataDir: dir}); code != 2 {
		t.Fatalf("expected exit 2 for empty args, got %d", code)
	}
	if code, _, _ := runCLI(ctx, []string{"unknown-cmd"}, Config{DataDir: dir}); code != 2 {
		t.Fatalf("expected exit 2 for unknown cmd, got %d", code)
	}
	if code, _, _ := runCLI(ctx, []string{"serve", "extra"}, Config{DataDir: dir}); code != 2 {
		t.Fatalf("expected exit 2 for extra serve arg, got %d", code)
	}

	// Simulate an interrupted online restore so migrate executes recover -> pre-migration-backup -> dbmate -> serve in order.
	files := sqlite.NewRestoreFiles(filepath.Join(dir, "releases.db"))
	if err := files.SaveOriginal(ctx); err != nil {
		t.Fatal(err)
	}
	if err := files.Persist(&backup.RestoreReceipt{
		ID:            "rec-1",
		TokenHash:     "deadbeef",
		IssuedAt:      float64(time.Now().Unix()),
		State:         "running",
		Phase:         "switching",
		OriginalSaved: true,
	}); err != nil {
		t.Fatal(err)
	}
	// Make a synthetic pending migration file in a temp migrations dir to verify pre-migration-backup fires before dbmate.
	pendingMigDir := t.TempDir()
	entries, _ := os.ReadDir(migDir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			raw, _ := os.ReadFile(filepath.Join(migDir, e.Name()))
			_ = os.WriteFile(filepath.Join(pendingMigDir, e.Name()), raw, 0o600)
		}
	}
	_ = os.WriteFile(filepath.Join(pendingMigDir, "20990101000001_future.sql"), []byte("-- migrate:up\nSELECT 1;\n-- migrate:down\n"), 0o600)

	var steps []string
	var gotURL, gotMigDir string
	cfg := Config{
		DataDir:       dir,
		MigrationsDir: migDir,
		LookupEnv:     envMap(map[string]string{"DBMATE_MIGRATIONS_DIR": pendingMigDir}),
		RunDBMate: func(ctx context.Context, dbURL, mDir string) error {
			steps = append(steps, "dbmate")
			gotURL = dbURL
			gotMigDir = mDir
			return nil
		},
		ServeFunc: func(ctx context.Context, listenAddr, dataDir string) error {
			steps = append(steps, "serve:"+listenAddr+":"+dataDir)
			return nil
		},
	}

	code, stdout, stderr := runCLI(ctx, []string{"migrate-and-serve"}, cfg)
	if code != 0 {
		t.Fatalf("migrate-and-serve failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "Interrupted online restore checked before startup.") {
		t.Fatalf("expected recover-online-restore output, got: %s", stdout)
	}
	if !strings.Contains(stdout, "Pre-migration backup:") {
		t.Fatalf("expected pre-migration backup output, got: %s", stdout)
	}
	if gotURL != "sqlite://"+filepath.Join(dir, "releases.db") || gotMigDir != pendingMigDir {
		t.Fatalf("unexpected dbmate args: url=%q migDir=%q", gotURL, gotMigDir)
	}
	wantSteps := []string{"dbmate", "serve:" + DefaultListenAddr + ":" + dir}
	if !reflect.DeepEqual(steps, wantSteps) {
		t.Fatalf("steps=%v want %v", steps, wantSteps)
	}

	// If dbmate fails, migrate-and-serve must abort with exit 1 and NEVER start serve.
	serveCalled := false
	failCfg := Config{
		DataDir:       dir,
		MigrationsDir: migDir,
		LookupEnv:     envMap(nil),
		RunDBMate:     func(context.Context, string, string) error { return errors.New("dbmate failed") },
		ServeFunc:     func(context.Context, string, string) error { serveCalled = true; return nil },
	}
	if code, _, stderr := runCLI(ctx, []string{"migrate-and-serve"}, failCfg); code != 1 || serveCalled || !strings.Contains(stderr, "dbmate failed") {
		t.Fatalf("expected fail-closed on dbmate error: code=%d serveCalled=%v stderr=%s", code, serveCalled, stderr)
	}

	// Retired RELEASETRACKER_DB_PATH pointing elsewhere must reject migrate/operator commands with exit 1.
	legacyCfg := Config{
		DataDir:       dir,
		MigrationsDir: migDir,
		LookupEnv:     envMap(map[string]string{sqlite.LegacyDBPathEnv: filepath.Join(t.TempDir(), "other.db")}),
		RunDBMate:     func(context.Context, string, string) error { t.Fatal("dbmate must not run"); return nil },
	}
	for _, cmd := range []string{"migrate", "recover-online-restore", "pre-migration-backup", "import-legacy-settings", "audit-database", "prune-orphans", "acknowledge-restore", "reset-admin-password"} {
		if code, _, stderr := runCLI(ctx, []string{cmd}, legacyCfg); code != 1 || !strings.Contains(stderr, "RELEASETRACKER_DB_PATH is retired") {
			t.Fatalf("%s expected retired override rejection, got code=%d stderr=%s", cmd, code, stderr)
		}
	}
	// Pointing RELEASETRACKER_DB_PATH at the fixed releases.db itself is allowed.
	samePathCfg := Config{
		DataDir:       dir,
		MigrationsDir: migDir,
		LookupEnv:     envMap(map[string]string{sqlite.LegacyDBPathEnv: filepath.Join(dir, "releases.db")}),
	}
	if code, _, stderr := runCLI(ctx, []string{"audit-database"}, samePathCfg); code != 0 {
		t.Fatalf("audit-database with matching RELEASETRACKER_DB_PATH failed: code=%d stderr=%s", code, stderr)
	}
}

func TestCLIImportLegacySettingsRefusalAndOnceSemantics(t *testing.T) {
	ctx := t.Context()

	// 1. Missing DB or keys must fail cleanly without creating any file.
	emptyDir := t.TempDir()
	code, _, stderr := runCLI(ctx, []string{"import-legacy-settings"}, Config{DataDir: emptyDir, LookupEnv: envMap(nil)})
	if code != 1 || !strings.Contains(stderr, "missing") {
		t.Fatalf("expected missing DB error, got code=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(emptyDir, "releases.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("import-legacy-settings must never create releases.db")
	}
	_ = os.WriteFile(filepath.Join(emptyDir, "releases.db"), []byte("x"), 0o600)
	code, _, stderr = runCLI(ctx, []string{"import-legacy-settings"}, Config{DataDir: emptyDir, LookupEnv: envMap(nil)})
	if code != 1 || !strings.Contains(stderr, "missing") {
		t.Fatalf("expected missing keys error, got code=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(emptyDir, "system-secrets.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("import-legacy-settings must never create system-secrets.json")
	}

	// 2. Existing DB: invalid boolean aborts whole transaction without writing marker; valid values import once and preserve saved values.
	dir, _ := buildMigratedFixture(t)
	dbPath := filepath.Join(dir, "releases.db")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: dbPath}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.worker_poll_seconds','9','2026-01-01'),('system.cors_origins','','2026-01-01')"); err != nil {
		t.Fatal(err)
	}

	badCode, _, badErr := runCLI(ctx, []string{"import-legacy-settings"}, Config{
		DataDir:   dir,
		LookupEnv: envMap(map[string]string{"RELEASETRACKER_PRE_MIGRATION_BACKUP": "yes"}),
	})
	if badCode != 1 || !strings.Contains(badErr, "must be 0 or 1") {
		t.Fatalf("expected 0/1 validation error, got code=%d stderr=%s", badCode, badErr)
	}
	var markerCount int
	_ = db.QueryRow("SELECT COUNT(*) FROM settings WHERE key='system.legacy_policy_imported'").Scan(&markerCount)
	if markerCount != 0 {
		t.Fatalf("failed import must not write import marker")
	}

	validToken := "0123456789abcdef0123456789abcdef01234567"
	code, stdout, stderr := runCLI(ctx, []string{"import-legacy-settings"}, Config{
		DataDir: dir,
		LookupEnv: envMap(map[string]string{
			"RELEASETRACKER_MUTATION_CONCURRENCY": "3",
			"RELEASETRACKER_WORKER_POLL_SECONDS":  "5",
			"RELEASETRACKER_CORS_ORIGINS":         "https://evil.example",
			"RELEASETRACKER_PRE_MIGRATION_BACKUP": "0",
			"FORWARDED_ALLOW_IPS":                 "10.0.0.1,10.0.0.0/24",
			"RELEASETRACKER_METRICS_TOKEN":        validToken,
		}),
	})
	if code != 0 || !strings.Contains(stdout, "Imported 4 legacy policy settings; previously saved values win.") {
		t.Fatalf("unexpected import result: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	checkSetting := func(k, want string) {
		t.Helper()
		var got string
		if err := db.QueryRow("SELECT value FROM settings WHERE key=?", k).Scan(&got); err != nil || got != want {
			t.Fatalf("setting %s: got=%q err=%v want=%q", k, got, err, want)
		}
	}
	wantDigest, _ := observability.EncodeToken(validToken)
	checkSetting("system.mutation_concurrency", "3")
	checkSetting("system.worker_poll_seconds", "9")
	checkSetting("system.cors_origins", "")
	checkSetting("system.pre_migration_backup", "false")
	checkSetting("system.forwarded_allow_ips", "10.0.0.1\n10.0.0.0/24")
	checkSetting("system.metrics_token_digest", wantDigest)
	checkSetting("system.legacy_policy_imported", "true")

	// Second run is a no-op and preserves subsequent edits.
	_, _ = db.Exec("UPDATE settings SET value='2' WHERE key='system.mutation_concurrency'")
	code, stdout, _ = runCLI(ctx, []string{"import-legacy-settings"}, Config{
		DataDir:   dir,
		LookupEnv: envMap(map[string]string{"RELEASETRACKER_MUTATION_CONCURRENCY": "3"}),
	})
	if code != 0 || !strings.Contains(stdout, "Imported 0 legacy policy settings") {
		t.Fatalf("second import should report 0, got code=%d stdout=%q", code, stdout)
	}
	checkSetting("system.mutation_concurrency", "2")
}

func TestCLIResetAdminPasswordSafetyAndSideEffects(t *testing.T) {
	ctx := t.Context()
	dir, _ := buildMigratedFixture(t)
	dbPath := filepath.Join(dir, "releases.db")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: dbPath}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	oldHash, _ := bcrypt.GenerateFromPassword([]byte("admin"), bcrypt.MinCost)
	_, err = db.Exec(`
		INSERT INTO users(id,username,email,password_hash,created_at) VALUES(1,'admin','a@example.invalid',?,'2026-01-01'),(2,'viewer','v@example.invalid','','2026-01-01');
		INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.admin_user_id','1','2026-01-01'),('system.admin_password_reset_required','true','2026-01-01');
		INSERT INTO sessions(user_id,token_hash,expires_at,created_at) VALUES(1,'admin-sess','2099-01-01','2026-01-01'),(2,'viewer-sess','2099-01-01','2026-01-01');
	`, string(oldHash))
	if err != nil {
		t.Fatal(err)
	}

	makePrompt := func(answers ...string) func(string) (string, error) {
		idx := 0
		return func(string) (string, error) {
			if idx >= len(answers) {
				return "", errors.New("eof")
			}
			a := answers[idx]
			idx++
			return a, nil
		}
	}

	// Mismatch, empty, and legacy "admin" must all fail with exit 1.
	for _, tc := range []struct {
		name string
		a, b string
		want string
	}{
		{"mismatch", "secret-1", "secret-2", "do not match"},
		{"empty", "", "", "must not be empty"},
		{"legacy-admin", "admin", "admin", "legacy password 'admin'"},
	} {
		code, _, stderr := runCLI(ctx, []string{"reset-admin-password"}, Config{
			DataDir:      dir,
			LookupEnv:    envMap(nil),
			ReadPassword: makePrompt(tc.a, tc.b),
		})
		if code != 1 || !strings.Contains(stderr, tc.want) {
			t.Fatalf("%s: got code=%d stderr=%q want %q", tc.name, code, stderr, tc.want)
		}
	}

	// Valid reset succeeds, updates hash, removes reset-required marker, revokes admin sessions, keeps viewer session.
	code, stdout, stderr := runCLI(ctx, []string{"reset-admin-password"}, Config{
		DataDir:      dir,
		LookupEnv:    envMap(nil),
		ReadPassword: makePrompt("new-operator-secret-42", "new-operator-secret-42"),
	})
	if code != 0 || !strings.Contains(stdout, "Administrator password reset complete; existing sessions were revoked.") {
		t.Fatalf("valid reset failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var newHash string
	if err := db.QueryRow("SELECT password_hash FROM users WHERE id=1").Scan(&newHash); err != nil {
		t.Fatal(err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(newHash), []byte("new-operator-secret-42")); err != nil {
		t.Fatalf("updated bcrypt hash failed verification: %v", err)
	}
	var resetFlag, adminSess, viewerSess int
	_ = db.QueryRow("SELECT COUNT(*) FROM settings WHERE key='system.admin_password_reset_required'").Scan(&resetFlag)
	_ = db.QueryRow("SELECT COUNT(*) FROM sessions WHERE user_id=1").Scan(&adminSess)
	_ = db.QueryRow("SELECT COUNT(*) FROM sessions WHERE user_id=2").Scan(&viewerSess)
	if resetFlag != 0 || adminSess != 0 || viewerSess != 1 {
		t.Fatalf("unexpected post-reset state: resetFlag=%d adminSess=%d viewerSess=%d", resetFlag, adminSess, viewerSess)
	}
}

func TestCLIAuditPruneInspectRestoreAndAcknowledge(t *testing.T) {
	ctx := t.Context()
	dir, migDir := buildMigratedFixture(t)
	dbPath := filepath.Join(dir, "releases.db")
	rawDB, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=rw&_pragma=foreign_keys(0)"}).String())
	if err != nil {
		t.Fatal(err)
	}
	// Inject a deleted-parent orphan row in source_fetch_runs.
	if _, err := rawDB.Exec("INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,status,started_at,created_at) VALUES(999,88888,'manual','success','2026-01-01T00:00:00','2026-01-01T00:00:00')"); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	rawDB.Close()

	cfg := Config{DataDir: dir, MigrationsDir: migDir, LookupEnv: envMap(nil)}

	// 1. audit-database is read-only and rejects orphan with exit 1 while printing Foreign key violation.
	code, stdout, stderr := runCLI(ctx, []string{"audit-database"}, cfg)
	if code != 1 || !strings.Contains(stdout, "Foreign key violation: table=source_fetch_runs") || !strings.Contains(stderr, "foreign key") {
		t.Fatalf("audit-database expected FK failure: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// 2. prune-orphans --dry-run previews without modifying live DB.
	code, stdout, stderr = runCLI(ctx, []string{"prune-orphans", "--dry-run"}, cfg)
	if code != 0 || strings.TrimSpace(stdout) != `{"affected_rows":{"source_fetch_runs":1},"dry_run":true}` {
		t.Fatalf("prune-orphans --dry-run unexpected: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	// Without --confirm-stopped, prune-orphans refuses with exit 1.
	if code, _, _ := runCLI(ctx, []string{"prune-orphans"}, cfg); code != 1 {
		t.Fatalf("prune-orphans without --confirm-stopped expected exit 1, got %d", code)
	}

	// 3. prune-orphans --confirm-stopped creates unmodified safety archive first, then prunes live DB.
	code, stdout, stderr = runCLI(ctx, []string{"prune-orphans", "--confirm-stopped"}, cfg)
	if code != 0 || !strings.Contains(stdout, "Unmodified database/key safety copy") || !strings.Contains(stdout, `{"affected_rows":{"source_fetch_runs":1}}`) {
		t.Fatalf("prune-orphans --confirm-stopped failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	// Safety archive must exist in backups/.
	backupEntries, _ := os.ReadDir(filepath.Join(dir, "backups"))
	if len(backupEntries) != 1 || !strings.HasSuffix(backupEntries[0].Name(), ".zip") {
		t.Fatalf("expected 1 safety zip in backups/, got %v", backupEntries)
	}

	// 4. audit-database now passes cleanly!
	code, stdout, stderr = runCLI(ctx, []string{"audit-database"}, cfg)
	if code != 0 || !strings.Contains(stdout, "Database relationships verified; no data changed.") {
		t.Fatalf("audit-database after prune failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// 5. Create a clean verified backup via InstanceBackup and exercise inspect-backup + restore-backup + acknowledge-restore.
	keysRaw, err := os.ReadFile(filepath.Join(dir, "system-secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	archivePath, err := sqlite.CreateArchive(ctx, dbPath, keysRaw, filepath.Join(dir, "backups"), sqlite.CreateArchiveOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// inspect-backup and restore-backup ignore retired RELEASETRACKER_DB_PATH (matching cli.py).
	withRetired := Config{
		DataDir:   dir,
		LookupEnv: envMap(map[string]string{sqlite.LegacyDBPathEnv: "/somewhere/else/releases.db"}),
	}
	code, stdout, stderr = runCLI(ctx, []string{"inspect-backup", archivePath}, withRetired)
	if code != 0 || !strings.Contains(stdout, "\"format\": 1") {
		t.Fatalf("inspect-backup failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	destDir := filepath.Join(t.TempDir(), "restored-cli")
	// Missing --destination -> exit 2.
	if code, _, _ := runCLI(ctx, []string{"restore-backup", archivePath}, withRetired); code != 2 {
		t.Fatalf("restore-backup missing --destination expected exit 2, got %d", code)
	}
	// Missing --confirm-stopped -> exit 1 and destDir not created.
	if code, _, _ := runCLI(ctx, []string{"restore-backup", archivePath, "--destination", destDir}, withRetired); code != 1 {
		t.Fatalf("restore-backup without --confirm-stopped expected exit 1, got %d", code)
	}
	if _, err := os.Stat(destDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore-backup without confirmation must not create destination")
	}
	// Confirmed restore succeeds and sets restore.review_required.
	code, stdout, stderr = runCLI(ctx, []string{"restore-backup", archivePath, "--destination", destDir, "--confirm-stopped"}, withRetired)
	if code != 0 || !strings.Contains(stdout, "Restored to a new directory") || !strings.Contains(stdout, "\"format\": 1") {
		t.Fatalf("restore-backup confirmed failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// 6. acknowledge-restore on restored dir requires --confirm-reviewed and clears only the marker.
	restoredCfg := Config{DataDir: destDir, LookupEnv: envMap(nil)}
	if code, _, _ := runCLI(ctx, []string{"acknowledge-restore"}, restoredCfg); code != 1 {
		t.Fatalf("acknowledge-restore without flag expected exit 1, got %d", code)
	}
	if _, ok := sqlite.StoredSettingReadOnly(ctx, filepath.Join(destDir, "releases.db"), backup.ReviewSettingKey); !ok {
		t.Fatalf("restore.review_required should remain set before confirmation")
	}
	code, stdout, stderr = runCLI(ctx, []string{"acknowledge-restore", "--confirm-reviewed"}, restoredCfg)
	if code != 0 || !strings.Contains(stdout, "Old tasks and approvals remain revoked.") {
		t.Fatalf("acknowledge-restore failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, ok := sqlite.StoredSettingReadOnly(ctx, filepath.Join(destDir, "releases.db"), backup.ReviewSettingKey); ok {
		t.Fatalf("restore.review_required should be removed after confirmation")
	}

	// 7. pre-migration-backup respects system.pre_migration_backup=false.
	restDB, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(destDir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = restDB.Exec("INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.pre_migration_backup','false','2026-01-01')")
	restDB.Close()
	code, stdout, stderr = runCLI(ctx, []string{"pre-migration-backup"}, Config{DataDir: destDir, MigrationsDir: migDir, LookupEnv: envMap(nil)})
	if code != 0 || !strings.Contains(stdout, "Pre-migration backup disabled by system.pre_migration_backup=false") {
		t.Fatalf("pre-migration-backup disabled mismatch: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestReleasedCLICommandsOracle(t *testing.T) {
	dir := os.Getenv("RT_CLI_ORACLE_DB")
	if dir == "" {
		t.Skip("requires released cli-commands oracle")
	}
	ctx := t.Context()

	var meta struct {
		LegacyZip     string            `json:"legacy_zip"`
		ImportEnv     map[string]string `json:"import_env"`
		ExpectedCodes map[string]int    `json:"expected_codes"`
		ImportValues  map[string]string `json:"import_values"`
		DryRunCounts  map[string]int64  `json:"dry_run_counts"`
		ResetPassword string            `json:"reset_password"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "cli_meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}

	copyBase := func(t *testing.T, sub string) string {
		t.Helper()
		dst := filepath.Join(t.TempDir(), sub)
		if err := os.MkdirAll(dst, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"releases.db", "system-secrets.json"} {
			if err := backup.AtomicCopy(filepath.Join(dir, f), filepath.Join(dst, f)); err != nil {
				t.Fatal(err)
			}
		}
		return dst
	}

	checkCode := func(name string, got int) {
		t.Helper()
		want, ok := meta.ExpectedCodes[name]
		if !ok {
			t.Fatalf("missing oracle expected code for %s", name)
		}
		if got != want {
			t.Fatalf("%s: exit code=%d want %d", name, got, want)
		}
	}

	migDir := filepath.Join("..", "..", "..", "backend", "dbmate", "migrations")

	// 1. audit-database on orphan DB -> fails; prune-orphans dry-run / unconfirmed / confirmed -> passes audit.
	d1 := copyBase(t, "audit-prune")
	c, _, _ := runCLI(ctx, []string{"audit-database"}, Config{DataDir: d1, MigrationsDir: migDir, LookupEnv: envMap(nil)})
	checkCode("audit-orphan", c)

	c, dryOut, _ := runCLI(ctx, []string{"prune-orphans", "--dry-run"}, Config{DataDir: d1, MigrationsDir: migDir, LookupEnv: envMap(nil)})
	checkCode("prune-dry-run", c)
	var dryPayload struct {
		DryRun       bool             `json:"dry_run"`
		AffectedRows map[string]int64 `json:"affected_rows"`
	}
	if err := json.Unmarshal([]byte(dryOut), &dryPayload); err != nil || !dryPayload.DryRun || !reflect.DeepEqual(dryPayload.AffectedRows, meta.DryRunCounts) {
		t.Fatalf("dry-run mismatch: out=%q want=%#v", dryOut, meta.DryRunCounts)
	}

	c, _, _ = runCLI(ctx, []string{"prune-orphans"}, Config{DataDir: d1, MigrationsDir: migDir, LookupEnv: envMap(nil)})
	checkCode("prune-unconfirmed", c)

	c, _, _ = runCLI(ctx, []string{"prune-orphans", "--confirm-stopped"}, Config{DataDir: d1, MigrationsDir: migDir, LookupEnv: envMap(nil)})
	checkCode("prune-confirmed", c)

	c, _, _ = runCLI(ctx, []string{"audit-database"}, Config{DataDir: d1, MigrationsDir: migDir, LookupEnv: envMap(nil)})
	checkCode("audit-clean", c)

	// 2. import-legacy-settings on clean copy matches 1.1.19 saved values byte-for-byte.
	d2 := copyBase(t, "legacy-import")
	c, _, errStr := runCLI(ctx, []string{"import-legacy-settings"}, Config{DataDir: d2, LookupEnv: envMap(meta.ImportEnv)})
	checkCode("import-legacy-once", c)
	if c != 0 {
		t.Fatalf("import-legacy-settings err: %s", errStr)
	}
	db2, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(d2, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range meta.ImportValues {
		var got string
		if err := db2.QueryRow("SELECT value FROM settings WHERE key=?", k).Scan(&got); err != nil || got != want {
			db2.Close()
			t.Fatalf("imported setting %s mismatch vs 1.1.19: got=%q err=%v want=%q", k, got, err, want)
		}
	}
	db2.Close()

	// 3. inspect-backup & restore-backup (unconfirmed + confirmed) & acknowledge-restore on 1.1.19 ZIP.
	legacyZip := filepath.Join(dir, meta.LegacyZip)
	c, _, _ = runCLI(ctx, []string{"inspect-backup", legacyZip}, Config{DataDir: d2, LookupEnv: envMap(nil)})
	checkCode("inspect-backup", c)

	destDir := filepath.Join(t.TempDir(), "restored")
	c, _, _ = runCLI(ctx, []string{"restore-backup", legacyZip, "--destination", destDir}, Config{DataDir: d2, LookupEnv: envMap(nil)})
	checkCode("restore-unconfirmed", c)

	c, _, _ = runCLI(ctx, []string{"restore-backup", legacyZip, "--destination", destDir, "--confirm-stopped"}, Config{DataDir: d2, LookupEnv: envMap(nil)})
	checkCode("restore-confirmed", c)

	c, _, _ = runCLI(ctx, []string{"acknowledge-restore"}, Config{DataDir: destDir, LookupEnv: envMap(nil)})
	checkCode("ack-unconfirmed", c)

	c, _, _ = runCLI(ctx, []string{"acknowledge-restore", "--confirm-reviewed"}, Config{DataDir: destDir, LookupEnv: envMap(nil)})
	checkCode("ack-confirmed", c)

	// 4. pre-migration-backup (no pending migrations) & recover-online-restore & legacy path rejection.
	c, _, _ = runCLI(ctx, []string{"pre-migration-backup"}, Config{DataDir: d1, MigrationsDir: migDir, LookupEnv: envMap(nil)})
	checkCode("pre-mig-noop", c)

	c, _, _ = runCLI(ctx, []string{"recover-online-restore"}, Config{DataDir: d1, LookupEnv: envMap(nil)})
	checkCode("recover-noop", c)

	c, _, _ = runCLI(ctx, []string{"audit-database"}, Config{DataDir: d1, LookupEnv: envMap(map[string]string{sqlite.LegacyDBPathEnv: "/other/releases.db"})})
	checkCode("legacy-override-rejected", c)

	// 5. reset-admin-password and export DB for 1.1.19 AuthService login verification!
	d3 := copyBase(t, "reset-admin")
	i := 0
	c, _, errStr = runCLI(ctx, []string{"reset-admin-password"}, Config{
		DataDir:   d3,
		LookupEnv: envMap(nil),
		ReadPassword: func(string) (string, error) {
			i++
			return meta.ResetPassword, nil
		},
	})
	checkCode("reset-admin-ok", c)
	if c != 0 {
		t.Fatalf("reset-admin failed: %s", errStr)
	}
	if err := backup.AtomicCopy(filepath.Join(d3, "releases.db"), filepath.Join(dir, "go_reset.db")); err != nil {
		t.Fatal(err)
	}
}

func TestCLIDataDirOverrideAndFreshMigrateDir(t *testing.T) {
	ctx := t.Context()
	migDir := filepath.Join("..", "..", "..", "backend", "dbmate", "migrations")

	// RELEASETRACKER_DATA_DIR overrides DefaultDataDir and creates the directory before dbmate runs.
	freshDir := filepath.Join(t.TempDir(), "nested", "data")
	var gotDBURL, gotMigDir, gotServeDir string
	cfg := DefaultConfig()
	cfg.LookupEnv = envMap(map[string]string{
		"RELEASETRACKER_DATA_DIR": freshDir,
		"DBMATE_MIGRATIONS_DIR":   migDir,
	})
	cfg.RunDBMate = func(_ context.Context, dbURL, mDir string) error {
		gotDBURL, gotMigDir = dbURL, mDir
		st, err := os.Stat(freshDir)
		if err != nil || !st.IsDir() {
			t.Fatalf("expected fresh data dir to exist before dbmate: err=%v", err)
		}
		return nil
	}
	cfg.ServeFunc = func(_ context.Context, _, dataDir string) error {
		gotServeDir = dataDir
		return nil
	}
	if code, _, stderr := runCLI(ctx, []string{"migrate-and-serve"}, cfg); code != 0 {
		t.Fatalf("migrate-and-serve with RELEASETRACKER_DATA_DIR failed: code=%d stderr=%s", code, stderr)
	}
	if want := "sqlite://" + filepath.Join(freshDir, "releases.db"); gotDBURL != want {
		t.Fatalf("unexpected dbmate URL: got %q want %q", gotDBURL, want)
	}
	if gotMigDir != migDir || gotServeDir != freshDir {
		t.Fatalf("unexpected dirs: mig=%q serve=%q", gotMigDir, gotServeDir)
	}

	// Explicit Config.DataDir takes precedence over RELEASETRACKER_DATA_DIR.
	explicitDir := t.TempDir()
	var explicitServeDir string
	explicitCfg := Config{
		DataDir:   explicitDir,
		LookupEnv: envMap(map[string]string{"RELEASETRACKER_DATA_DIR": freshDir}),
		ServeFunc: func(_ context.Context, _, dataDir string) error {
			explicitServeDir = dataDir
			return nil
		},
	}
	if code, _, stderr := runCLI(ctx, []string{"serve"}, explicitCfg); code != 0 || explicitServeDir != explicitDir {
		t.Fatalf("explicit DataDir was overridden: code=%d dir=%q stderr=%s", code, explicitServeDir, stderr)
	}

	// Retired RELEASETRACKER_DB_PATH is still rejected against the overridden data dir.
	rejectCfg := DefaultConfig()
	rejectCfg.LookupEnv = envMap(map[string]string{
		"RELEASETRACKER_DATA_DIR": freshDir,
		sqlite.LegacyDBPathEnv:    filepath.Join(t.TempDir(), "other.db"),
	})
	rejectCfg.RunDBMate = func(context.Context, string, string) error { t.Fatal("dbmate must not run"); return nil }
	if code, _, stderr := runCLI(ctx, []string{"migrate"}, rejectCfg); code != 1 || !strings.Contains(stderr, "RELEASETRACKER_DB_PATH is retired") {
		t.Fatalf("expected retired RELEASETRACKER_DB_PATH rejection, got code=%d stderr=%s", code, stderr)
	}
}
