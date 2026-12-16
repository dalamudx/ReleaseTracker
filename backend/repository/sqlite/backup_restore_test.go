package sqlite

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	domainid "github.com/dalamudx/ReleaseTracker/backend/domain/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/backup"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/observability"
	"github.com/fernet/fernet-go"
	"github.com/gin-gonic/gin"
)

func seedIntentFixtures(t *testing.T, q *Queue) {
	t.Helper()
	nowISO := time.Now().UTC().Format("2006-01-02T15:04:05")
	nowTS := float64(time.Now().Unix())
	table, binding, typeColumn := "deployment_environments", "deployment_environment_id", "deployment_environment_type"
	if q.legacy {
		table, binding, typeColumn = "runtime_connections", "runtime_connection_id", "runtime_type"
	}
	execQueue(t, q, "INSERT OR IGNORE INTO "+table+"(id,name,type,config,created_at,updated_at) VALUES(1,'c','docker','{}',?,?)", nowISO, nowISO)
	execQueue(t, q, "INSERT OR IGNORE INTO executors(id,name,"+typeColumn+","+binding+",tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'ex','docker',1,'app',1,'immediate','{}',?,?)", nowISO, nowISO)
	execQueue(t, q, "INSERT OR IGNORE INTO notifiers(id,name,type,url,events,enabled,created_at,updated_at) VALUES(1,'n','webhook','https://example.test/h','[\"error\",\"new_release\"]',1,?,?)", nowISO, nowISO)
	execQueue(t, q, "INSERT OR IGNORE INTO aggregate_trackers(id,name,description,enabled,created_at,updated_at) VALUES(1,'app','App',1,?,?)", nowISO, nowISO)
	execQueue(t, q, "INSERT OR IGNORE INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,source_rank,enabled,created_at,updated_at) VALUES(11,1,'gh','github','{}',0,1,?,?)", nowISO, nowISO)
	execQueue(t, q, "INSERT OR IGNORE INTO oauth_states(state,provider_slug,code_verifier,nonce,flow_type,browser_binding_hash,expires_at) VALUES('st-1','p','cv','n','login','bbh',?)", nowISO)

	// Deploy task (queued+approval_pending), recover task (needs_attention), fetch task (queued)
	execQueue(t, q, "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at,owner,lease_until) VALUES(501,'deploy','rk1','dk1','ex','running','{}',0,0,1,0,?,?, 'w1', 9999999999)", nowTS, nowTS)
	execQueue(t, q, "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at,owner,lease_until) VALUES(502,'recover','rk2','dk2','ex','needs_attention','{}',0,1,0,0,?,?, 'w1', 9999999999)", nowTS, nowTS)
	execQueue(t, q, "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at,owner,lease_until) VALUES(503,'fetch','rk3','dk3','app','queued','{}',0,0,0,0,?,?, NULL, NULL)", nowTS, nowTS)
	execQueue(t, q, "INSERT INTO task_attempts(task_id,attempt,owner,started_at,finished_at,state) VALUES(501,1,'w1',?,NULL,'running'),(503,1,'w1',?,NULL,'running')", nowTS, nowTS)

	execQueue(t, q, "INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(10,501,1,'t','fp','ik','eh','{}','approved','manual',?,?)", nowTS, nowTS+3600)
	execQueue(t, q, "INSERT INTO executor_run_history(id,executor_id,from_version,to_version,status,started_at,created_at) VALUES(20,1,'1.0','1.1','running',?,?)", nowISO, nowISO)
	execQueue(t, q, "INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at,state) VALUES(501,20,1,'s',json_object(?,1,?,'docker'),'{}','{}',?,?,?,'waiting')", binding, typeColumn, nowTS, nowTS+600, nowTS)
	execQueue(t, q, "INSERT INTO executor_snapshots(id,executor_id,snapshot_data,created_at,updated_at) VALUES(40,1,'{}',?,?)", nowISO, nowISO)
	execQueue(t, q, "INSERT INTO executor_snapshot_claims(snapshot_id,executor_id,executor_run_id,claimed_at) VALUES(40,1,20,?)", nowISO)
	execQueue(t, q, "INSERT INTO executor_desired_state(executor_id,desired_state_revision,desired_target,desired_target_fingerprint,pending,claimed_by,claimed_at,claim_until,last_completed_revision,created_at,updated_at) VALUES(1,'rev-5','{}','fp',1,'w1',?,?,'rev-2',?,?)", nowISO, nowISO, nowISO, nowISO)
	execQueue(t, q, "INSERT INTO executor_notification_intents(run_id,final_result,payload,notify_health_result,status,attempts,available_at,created_at) VALUES(20,'success',json_object(?,'docker'),1,'pending',0,?,?)", typeColumn, nowTS, nowTS)
	execQueue(t, q, "INSERT INTO deployment_admission_events(id,plan_id,event,payload,created_at,attempts,due_at,expanded_at) VALUES(60,10,'executor_approval_required','{}',?,0,?,NULL)", nowTS, nowTS)
	execQueue(t, q, "INSERT INTO repository_webhooks(id,tracker_source_id,provider,enabled,auth_mode,secret,config,source_identity,generation,created_at,updated_at) VALUES('wh-1',11,'github',1,'hmac','s','{}','gh:app',1,?,?)", nowTS, nowTS)
	execQueue(t, q, "INSERT INTO webhook_deliveries(id,webhook_id,delivery_key,payload_hash,summary,state,received_at) VALUES(1,'wh-1','dk','ph','{}','accepted',?)", nowTS)
	execQueue(t, q, "INSERT INTO source_refresh_requests(delivery_id,tracker_source_id,webhook_generation,source_identity,state,due_at) VALUES(1,11,1,'gh:app','pending',?)", nowTS)
	execQueue(t, q, "INSERT INTO release_notification_outbox(notifier_id,event,dedupe_key,release,status,attempts,available_at,created_at) VALUES(1,'new_release','dk-rel','{}','pending',0,?,?)", nowTS, nowTS)
	execQueue(t, q, "INSERT INTO executor_notification_outbox(run_id,notifier_id,event,final_result,payload,status,attempts,available_at,created_at) VALUES(20,1,'executor_run_success','success','{}','sending',1,?,?)", nowTS, nowTS)
	execQueue(t, q, "INSERT INTO deployment_admission_notification_outbox(admission_event_id,notifier_id,event,payload,status,attempts,available_at,created_at) VALUES(60,1,'executor_approval_required','{}','pending',0,?,?)", nowTS, nowTS)
}

func TestBackupCreatePruneRetentionDeleteAndVerifyLatest(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()

	// Seed a real encrypted credential and a historical orphan row (with FK temporarily disabled on a separate conn).
	encTok, err := q.encryptSecret("ghp_backup_secret_token")
	if err != nil {
		t.Fatal(err)
	}
	nowISO := time.Now().UTC().Format("2006-01-02T15:04:05")
	execQueue(t, q, "INSERT INTO credentials(name,type,token,created_at,updated_at) VALUES('gh-cred','github',?,?,?)", encTok, nowISO, nowISO)
	execQueue(t, q, "INSERT INTO notifiers(id,name,type,url,events,enabled,created_at,updated_at) VALUES(1,'alerts','webhook','https://example.test/h','[\"error\"]',1,?,?)", nowISO, nowISO)

	// Insert a legacy orphan row into history table on a non-FK connection to verify copy-only pruning.
	rawDB, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: q.dbPath, RawQuery: "mode=rw&_pragma=foreign_keys(0)"}).String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec("INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,status,started_at,created_at) VALUES(999,88888,'manual','success',?,?)", nowISO, nowISO); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	rawDB.Close()

	var bc observability.BackupCounters
	clock := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	svc := NewInstanceBackup(q, InstanceBackupOptions{
		Now:      func() time.Time { return clock },
		Counters: &bc,
	})

	// 1. Create first backup -> verifies automatically, prunes orphan ONLY in copy, leaves live DB untouched.
	retain2 := 2
	p1, err := svc.Create(ctx, &retain2, false)
	if err != nil {
		t.Fatalf("first backup failed: %v", err)
	}
	if bc.LastSuccess() <= 0 || bc.Failures() != 0 {
		t.Fatalf("unexpected backup counters: last=%v fail=%d", bc.LastSuccess(), bc.Failures())
	}
	var liveOrphans int
	if err := q.db.QueryRow("SELECT COUNT(*) FROM source_fetch_runs WHERE id=999").Scan(&liveOrphans); err != nil || liveOrphans != 1 {
		t.Fatalf("live DB orphan must remain untouched, got %d %v", liveOrphans, err)
	}

	// Verify manifest recorded pruned_orphans and archive verifies cleanly.
	tmpVerify := t.TempDir()
	manifest, err := ValidateArchive(ctx, p1, tmpVerify)
	if err != nil {
		t.Fatalf("ValidateArchive p1 failed: %v", err)
	}
	version, err := os.ReadFile("../../../VERSION")
	if err != nil || manifest.Version != strings.TrimSpace(string(version)) || manifest.ApplicationVersion() == nil {
		t.Fatalf("backup version %q does not match VERSION; run make version: %v", manifest.Version, err)
	}
	if manifest.PrunedOrphans["source_fetch_runs"] != 1 {
		t.Fatalf("expected source_fetch_runs pruned=1, got %#v", manifest.PrunedOrphans)
	}

	// Deleting the only archive must fail with last_local_backup.
	if err := svc.Delete(ctx, filepath.Base(p1)); err == nil || err.Error() != "last_local_backup" {
		t.Fatalf("expected last_local_backup, got %v", err)
	}

	// 2. Create 2 more backups with retention=2, while holding download ref on p1 -> p1 is pinned and kept.
	dlPath, err := svc.AcquireDownload(filepath.Base(p1))
	if err != nil || dlPath != p1 {
		t.Fatalf("AcquireDownload failed: %v", err)
	}
	if err := svc.Delete(ctx, filepath.Base(p1)); err == nil || err.Error() != "backup_in_use" {
		t.Fatalf("expected backup_in_use, got %v", err)
	}
	clock = clock.Add(10 * time.Second)
	p2, err := svc.Create(ctx, &retain2, false)
	if err != nil {
		t.Fatalf("second backup failed: %v", err)
	}
	clock = clock.Add(10 * time.Second)
	p3, err := svc.Create(ctx, &retain2, false)
	if err != nil {
		t.Fatalf("third backup failed: %v", err)
	}
	if !backup.IsRegularFile(p1) {
		t.Fatalf("downloaded archive p1 must not be pruned while in use")
	}
	svc.ReleaseDownload(filepath.Base(p1))

	// Deleting p1 now succeeds; p2 & p3 remain.
	if err := svc.Delete(ctx, filepath.Base(p1)); err != nil {
		t.Fatalf("Delete p1 failed: %v", err)
	}
	if len(svc.Archives()) != 2 || filepath.Base(svc.Archives()[0]) != filepath.Base(p3) || filepath.Base(svc.Archives()[1]) != filepath.Base(p2) {
		t.Fatalf("unexpected remaining archives: %v", svc.Archives())
	}

	// 3. VerifyLatest passes on valid newest archive, then fails + enqueues system alert on corrupted archive.
	ok, err := svc.VerifyLatest(ctx)
	if err != nil || !ok {
		t.Fatalf("VerifyLatest valid failed: ok=%v err=%v", ok, err)
	}
	if err := os.WriteFile(p3, []byte("corrupted-zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	ok, err = svc.VerifyLatest(ctx)
	if err == nil || ok {
		t.Fatalf("expected VerifyLatest failure on corrupted zip")
	}
	if bc.Failures() != 1 {
		t.Fatalf("expected failure counter=1, got %d", bc.Failures())
	}
	var alertCount int
	if err := q.db.QueryRow("SELECT COUNT(*) FROM release_notification_outbox WHERE event='error' AND dedupe_key LIKE 'system|backup_failed:%:verification:%'").Scan(&alertCount); err != nil || alertCount != 1 {
		t.Fatalf("expected 1 verification failure alert in outbox, got %d %v", alertCount, err)
	}
}

func TestBackupAndKeyRotationMutualExclusion(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	encTok, err := q.encryptSecret("secret-for-rotation-race")
	if err != nil {
		t.Fatal(err)
	}
	nowISO := time.Now().UTC().Format("2006-01-02T15:04:05")
	execQueue(t, q, "INSERT INTO credentials(name,type,token,created_at,updated_at) VALUES('rot-cred','github',?,?,?)", encTok, nowISO, nowISO)

	svc := NewInstanceBackup(q, InstanceBackupOptions{})
	var wg sync.WaitGroup
	errCh := make(chan error, 12)
	archivesCh := make(chan string, 6)

	// Run 3 key rotations and 3 backups concurrently under -race; every resulting archive must self-verify.
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 3; i++ {
			if _, err := q.RotateEncryptionKey(ctx, nil, true); err != nil {
				errCh <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		retain10 := 10
		for i := 0; i < 3; i++ {
			p, err := svc.Create(ctx, &retain10, false)
			if err != nil {
				errCh <- err
				return
			}
			archivesCh <- p
			time.Sleep(5 * time.Millisecond)
		}
	}()
	wg.Wait()
	close(errCh)
	close(archivesCh)
	for err := range errCh {
		t.Fatalf("concurrent rotation/backup error: %v", err)
	}
	for p := range archivesCh {
		if err := VerifyArchive(ctx, p); err != nil {
			t.Fatalf("archive %s created during concurrent rotation failed verification: %v", p, err)
		}
	}

	// Pending encryption key in system-secrets.json must refuse backup with key_unavailable.
	var k fernet.Key
	_ = k.Generate()
	pending := k.Encode()
	q.keyMu.RLock()
	jwt, enc := q.jwtSecret, q.encKeyStr
	q.keyMu.RUnlock()
	if err := q.persistSecretsPayload(jwt, enc, &pending); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, nil, false); err == nil || !strings.Contains(err.Error(), "pending encryption key rotation") {
		t.Fatalf("expected pending key rotation rejection, got %v", err)
	}
	if code := svc.Status(ctx)["last_error_code"]; code != "key_unavailable" {
		t.Fatalf("expected last_error_code=key_unavailable, got %v", code)
	}
}

func buildCustomZip(t *testing.T, path string, files map[string][]byte, mutateHeader func(name string, h *zip.FileHeader)) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, data := range files {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(0o600)
		if mutateHeader != nil {
			mutateHeader(name, hdr)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func extractZipMap(t *testing.T, path string) map[string][]byte {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	for _, e := range zr.File {
		rc, err := e.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name] = b
	}
	return out
}

func TestBackupRestoreCompatibility(t *testing.T) {
	ctx := t.Context()
	q, _ := newTestQueue(t)
	svc := NewInstanceBackup(q, InstanceBackupOptions{})
	archive, err := svc.Create(ctx, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	members := extractZipMap(t, archive)
	var original backup.Manifest
	if err := json.Unmarshal(members["manifest.json"], &original); err != nil {
		t.Fatal(err)
	}
	ids := original.Migrations
	for _, tc := range []struct {
		name, version, want string
		ledger              []string
	}{
		{"newer-app", "v999.0.0-rc.1+build", backup.Newer, ids},
		{"future-schema", "1.1.19", backup.Newer, append(ids, "20990101000001")},
		{"gap", "1.1.19", backup.Incompatible, append([]string{ids[0]}, ids[2:]...)},
		{"missing", "", backup.Incompatible, nil},
		{"unknown", "1.0.0", backup.Incompatible, []string{"20000101000000"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := original
			m.Version, m.Migrations = tc.version, tc.ledger
			members["manifest.json"], _ = json.Marshal(m)
			path := filepath.Join(t.TempDir(), "incompatible.zip")
			buildCustomZip(t, path, members, nil)
			if info := backup.ReadArchiveInfo(path); info.Compatibility != tc.want {
				t.Fatalf("archive info: %+v", info)
			}
			if tc.want == backup.Newer {
				f, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if _, err := svc.ImportArchive(ctx, f); err == nil || err.Error() != "backup_newer_version" {
					t.Fatalf("unexpected import result: %v", err)
				}
			}
			if err := VerifyArchive(ctx, path); err == nil || errors.Is(err, errNewerBackup) != (tc.want == backup.Newer) {
				t.Fatalf("unexpected verify result: %v", err)
			}
		})
	}
}

func TestBackupRestoreFromInitialSchema(t *testing.T) {
	requireDBMate(t)
	ctx := t.Context()
	dir, _ := fixture(t)
	keys, err := os.ReadFile(filepath.Join(dir, "system-secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "initial.db")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	up, _ := parseDbmateSections(t, "../../dbmate/migrations/20000101000001_initial_schema.sql")
	if _, err := db.Exec(up + `
		CREATE TABLE schema_migrations(version TEXT PRIMARY KEY);
		INSERT INTO schema_migrations VALUES('20000101000001');
		INSERT INTO settings(key,value,updated_at) VALUES('system.timezone','Asia/Shanghai','now');`); err != nil {
		t.Fatal(err)
	}
	archive, err := CreateArchive(ctx, src, keys, t.TempDir(), CreateArchiveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	members := extractZipMap(t, archive)
	var manifest backup.Manifest
	if err := json.Unmarshal(members["manifest.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	manifest.Version = "1.1.19"
	members["manifest.json"], _ = json.Marshal(manifest)
	legacy := filepath.Join(t.TempDir(), "legacy.zip")
	buildCustomZip(t, legacy, members, nil)
	before, _ := backup.SHA256File(legacy)
	t.Setenv("DATABASE_URL", "sqlite://"+src)
	t.Setenv("DBMATE_MIGRATIONS_DIR", t.TempDir())
	dest := filepath.Join(t.TempDir(), "restore #1?")
	m, err := RestoreToNewDirectory(ctx, legacy, dest, time.Now())
	if err != nil || m.ApplicationVersion() != nil || m.Info().Compatibility != backup.Upgrade {
		t.Fatalf("initial restore: %v, %+v", err, m.Info())
	}
	q, err := OpenQueue(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	eqQuery(t, q, "Asia/Shanghai", "SELECT value FROM settings WHERE key='system.timezone'")
	eqQuery(t, q, currentVersions, "SELECT group_concat(version,' ') FROM (SELECT version FROM schema_migrations ORDER BY version)")
	if after, err := backup.SHA256File(legacy); err != nil || after != before {
		t.Fatal("restore changed the uploaded ZIP")
	}
	if versions, err := dbMigrationVersions(ctx, db); err != nil || !reflect.DeepEqual(versions, manifest.Migrations) {
		t.Fatal("restore migrated the live source")
	}
}

func TestBackupMigrationFailureLeavesSourceUntouched(t *testing.T) {
	ctx := t.Context()
	dir, _ := fixture(t)
	keys, err := os.ReadFile(filepath.Join(dir, "system-secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	path, err := CreateArchive(ctx, filepath.Join(dir, "releases.db"), keys, t.TempDir(), CreateArchiveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := backup.SHA256File(path)
	t.Setenv("PATH", t.TempDir())
	dest := filepath.Join(t.TempDir(), "restored")
	if _, err := RestoreToNewDirectory(ctx, path, dest, time.Now()); !errors.Is(err, errMigration) {
		t.Fatalf("expected migration failure: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("failed migration published a destination")
	}
	if after, err := backup.SHA256File(path); err != nil || after != before {
		t.Fatal("failed migration changed the archive")
	}
}

func TestBackupVersionUnavailable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "releasetracker-1791000000000000000-deadbeef.zip")
	for _, raw := range []string{
		`{`, `{"format":1}`, `{"format":1,"version":"1.1.19"}`,
		`{"format":1,"version":"not a version"}`,
		`{"format":1,"version":"9.9.9"}` + strings.Repeat(" ", backup.MaxKeyBytes),
	} {
		buildCustomZip(t, path, map[string][]byte{"manifest.json": []byte(raw)}, nil)
		if v := backup.ReadArchiveInfo(path).AppVersion; v != nil {
			t.Fatalf("unexpected version %q", *v)
		}
	}
}

func TestBackupTamperRejectionAndImportValidation(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	encTok, err := q.encryptSecret("secret-for-tamper-check")
	if err != nil {
		t.Fatal(err)
	}
	nowISO := time.Now().UTC().Format("2006-01-02T15:04:05")
	execQueue(t, q, "INSERT INTO credentials(name,type,token,created_at,updated_at) VALUES('t-cred','github',?,?,?)", encTok, nowISO, nowISO)

	fixedTime := time.Date(2026, 4, 10, 8, 30, 0, 0, time.UTC)
	svc := NewInstanceBackup(q, InstanceBackupOptions{Now: func() time.Time { return fixedTime }})
	goodZip, err := svc.Create(ctx, nil, false)
	if err != nil {
		t.Fatalf("create baseline zip: %v", err)
	}
	origFiles := extractZipMap(t, goodZip)

	cloneMap := func() map[string][]byte {
		m := map[string][]byte{}
		for k, v := range origFiles {
			cp := make([]byte, len(v))
			copy(cp, v)
			m[k] = cp
		}
		return m
	}

	rehashManifest := func(m map[string][]byte) {
		tmp := t.TempDir()
		_ = os.WriteFile(filepath.Join(tmp, "releases.db"), m["releases.db"], 0o600)
		_ = os.WriteFile(filepath.Join(tmp, "system-secrets.json"), m["system-secrets.json"], 0o600)
		var man backup.Manifest
		_ = json.Unmarshal(m["manifest.json"], &man)
		man.SHA256["releases.db"], _ = backup.SHA256File(filepath.Join(tmp, "releases.db"))
		man.SHA256["system-secrets.json"], _ = backup.SHA256File(filepath.Join(tmp, "system-secrets.json"))
		m["manifest.json"], _ = json.Marshal(man)
	}

	tmp := t.TempDir()
	cases := []struct {
		name  string
		build func(dst string)
	}{
		{
			name: "unexpected-member-name",
			build: func(dst string) {
				m := cloneMap()
				m["other.json"] = m["manifest.json"]
				delete(m, "manifest.json")
				buildCustomZip(t, dst, m, nil)
			},
		},
		{
			name: "extra-member",
			build: func(dst string) {
				m := cloneMap()
				m["evil.txt"] = []byte("x")
				buildCustomZip(t, dst, m, nil)
			},
		},
		{
			name: "symlink-member",
			build: func(dst string) {
				m := cloneMap()
				buildCustomZip(t, dst, m, func(name string, h *zip.FileHeader) {
					if name == "system-secrets.json" {
						h.SetMode(os.ModeSymlink | 0o777)
					}
				})
			},
		},
		{
			name: "checksum-mismatch",
			build: func(dst string) {
				m := cloneMap()
				m["system-secrets.json"] = append(m["system-secrets.json"], ' ')
				buildCustomZip(t, dst, m, nil)
			},
		},
		{
			name: "wrong-format-version",
			build: func(dst string) {
				m := cloneMap()
				var man backup.Manifest
				_ = json.Unmarshal(m["manifest.json"], &man)
				man.Format = 99
				m["manifest.json"], _ = json.Marshal(man)
				buildCustomZip(t, dst, m, nil)
			},
		},
		{
			name: "corrupted-sqlite-with-rehashed-manifest",
			build: func(dst string) {
				m := cloneMap()
				m["releases.db"] = []byte("not-a-sqlite-file")
				rehashManifest(m)
				buildCustomZip(t, dst, m, nil)
			},
		},
		{
			name: "wrong-encryption-key-with-rehashed-manifest",
			build: func(dst string) {
				m := cloneMap()
				var k fernet.Key
				_ = k.Generate()
				var keys map[string]any
				_ = json.Unmarshal(m["system-secrets.json"], &keys)
				keys["encryption_key"] = k.Encode()
				m["system-secrets.json"], _ = json.Marshal(keys)
				rehashManifest(m)
				buildCustomZip(t, dst, m, nil)
			},
		},
		{
			name: "fk-violation-with-rehashed-manifest",
			build: func(dst string) {
				m := cloneMap()
				dbFile := filepath.Join(t.TempDir(), "bad.db")
				_ = os.WriteFile(dbFile, m["releases.db"], 0o600)
				db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: dbFile, RawQuery: "mode=rw&_pragma=foreign_keys(0)"}).String())
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.Exec("INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,status,started_at,created_at) VALUES(777,99999,'manual','success',?,?)", nowISO, nowISO)
				db.Close()
				if err != nil {
					t.Fatal(err)
				}
				m["releases.db"], _ = os.ReadFile(dbFile)
				rehashManifest(m)
				buildCustomZip(t, dst, m, nil)
			},
		},
		{
			name: "migration-mismatch",
			build: func(dst string) {
				m := cloneMap()
				var man backup.Manifest
				_ = json.Unmarshal(m["manifest.json"], &man)
				man.Migrations = man.Migrations[:len(man.Migrations)-1]
				m["manifest.json"], _ = json.Marshal(man)
				buildCustomZip(t, dst, m, nil)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			badPath := filepath.Join(tmp, tc.name+".zip")
			tc.build(badPath)
			if err := VerifyArchive(ctx, badPath); err == nil {
				t.Fatalf("tampered archive %s unexpectedly passed VerifyArchive", tc.name)
			}
			f, err := os.Open(badPath)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			_, err = svc.ImportArchive(ctx, f)
			var invalid *backup.ManagementError
			if tc.name == "migration-mismatch" && (!errors.As(err, &invalid) || invalid.AppVersion == nil || *invalid.AppVersion != backup.AppVersion) {
				t.Fatal("missing declared version on incompatible import")
			}
			if err == nil || err.Error() != "backup_import_invalid" {
				t.Fatalf("expected backup_import_invalid for %s, got %v", tc.name, err)
			}
		})
	}

	// Importing a valid old archive must preserve its original manifest.created_at timestamp.
	foreign := cloneMap()
	var original backup.Manifest
	if err := json.Unmarshal(foreign["manifest.json"], &original); err != nil {
		t.Fatal(err)
	}
	original.Version = "1.2.0-rc.3"
	foreign["manifest.json"], _ = json.Marshal(original)
	foreignPath := filepath.Join(tmp, "renamed.zip")
	buildCustomZip(t, foreignPath, foreign, nil)
	f, err := os.Open(foreignPath)
	if err != nil {
		t.Fatal(err)
	}
	imported, err := svc.ImportArchive(ctx, f)
	f.Close()
	if err != nil {
		t.Fatalf("valid ImportArchive failed: %v", err)
	}
	gotTS, err := backup.ArchiveCreatedAt(imported)
	if err != nil {
		t.Fatal(err)
	}
	list, err := svc.List(ctx, true, nil)
	if err != nil || len(list.Items) != 2 {
		t.Fatalf("list after import: %v, %d archives", err, len(list.Items))
	}
	for _, item := range list.Items {
		want := backup.AppVersion
		if item.Name == filepath.Base(imported) {
			want = original.Version
		}
		if item.AppVersion == nil || *item.AppVersion != want {
			t.Fatalf("%s: expected version %q", item.Name, want)
		}
	}
	if int64(gotTS) != fixedTime.Unix() {
		t.Fatalf("imported archive did not preserve original created_at: got=%v want=%v", gotTS, fixedTime.Unix())
	}
}

func TestOfflineRestoreSafetyAndIntentQuarantine(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	_ = fixtureApprover(t, q) // creates active session
	encTok, err := q.encryptSecret("offline-restore-secret")
	if err != nil {
		t.Fatal(err)
	}
	nowISO := time.Now().UTC().Format("2006-01-02T15:04:05")
	execQueue(t, q, "INSERT INTO credentials(name,type,token,created_at,updated_at) VALUES('cred','github',?,?,?)", encTok, nowISO, nowISO)
	seedIntentFixtures(t, q)

	svc := NewInstanceBackup(q, InstanceBackupOptions{})
	archivePath, err := svc.Create(ctx, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	origHash, err := backup.SHA256File(archivePath)
	if err != nil {
		t.Fatal(err)
	}

	// Existing destination directory must be rejected.
	existing := t.TempDir()
	if _, err := RestoreToNewDirectory(ctx, archivePath, existing, time.Now()); err == nil {
		t.Fatalf("expected RestoreToNewDirectory to reject existing destination")
	}
	// Symlink destination must be rejected.
	symDest := filepath.Join(t.TempDir(), "sym-dest")
	if err := os.Symlink(existing, symDest); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreToNewDirectory(ctx, archivePath, symDest, time.Now()); err == nil {
		t.Fatalf("expected RestoreToNewDirectory to reject symlink destination")
	}

	destDir := filepath.Join(t.TempDir(), "restored-instance")
	if _, err := RestoreToNewDirectory(ctx, archivePath, destDir, time.Now()); err != nil {
		t.Fatalf("RestoreToNewDirectory failed: %v", err)
	}
	// Original ZIP must remain bit-for-bit untouched.
	afterHash, _ := backup.SHA256File(archivePath)
	if afterHash != origHash {
		t.Fatalf("RestoreToNewDirectory modified source ZIP")
	}

	// Restored directory must open cleanly as a valid Queue and decrypt credentials.
	q2, err := OpenQueue(ctx, destDir)
	if err != nil {
		t.Fatalf("OpenQueue on restored dir failed: %v", err)
	}
	defer q2.Close()

	checkCount := func(query string, want int) {
		t.Helper()
		var got int
		if err := q2.db.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: got=%d err=%v want=%d", query, got, err, want)
		}
	}
	checkCount("SELECT COUNT(*) FROM sessions", 0)
	checkCount("SELECT COUNT(*) FROM oauth_states", 0)
	checkCount("SELECT COUNT(*) FROM tasks WHERE id IN (501,502) AND state='cancelled' AND approval_pending=0 AND error_code='restore_review_required'", 2)
	checkCount("SELECT COUNT(*) FROM tasks WHERE id=503 AND state='queued'", 1)
	checkCount("SELECT COUNT(*) FROM deployment_plans WHERE id=10 AND state='cancelled'", 1)
	checkCount("SELECT COUNT(*) FROM deployment_observations WHERE task_id=501 AND state='completed' AND outcome='superseded'", 1)
	checkCount("SELECT COUNT(*) FROM executor_run_history WHERE id=20 AND status='failed' AND finished_at IS NOT NULL", 1)
	checkCount("SELECT COUNT(*) FROM task_attempts WHERE task_id=501 AND state='interrupted' AND error_code='restore_review_required' AND finished_at IS NOT NULL", 1)
	checkCount("SELECT COUNT(*) FROM executor_snapshot_claims", 0)
	checkCount("SELECT COUNT(*) FROM executor_desired_state WHERE executor_id=1 AND pending=0 AND last_completed_revision='rev-5' AND claimed_by IS NULL", 1)
	checkCount("SELECT COUNT(*) FROM executor_notification_intents WHERE status='expanded' AND expanded_at IS NOT NULL", 1)
	checkCount("SELECT COUNT(*) FROM deployment_admission_events WHERE id=60 AND expanded_at IS NOT NULL", 1)
	checkCount("SELECT COUNT(*) FROM source_refresh_requests WHERE state='ignored' AND reason='restore_review_required'", 1)
	checkCount("SELECT COUNT(*) FROM release_notification_outbox WHERE status='discarded'", 1)
	checkCount("SELECT COUNT(*) FROM executor_notification_outbox WHERE status='discarded'", 1)
	checkCount("SELECT COUNT(*) FROM deployment_admission_notification_outbox WHERE status='discarded'", 1)
	checkCount("SELECT COUNT(*) FROM settings WHERE key='restore.review_required'", 1)
}

type testRuntimeHarness struct {
	mu         sync.Mutex
	dir        string
	queue      *Queue
	backupSvc  *InstanceBackup
	paused     atomic.Bool
	activeWork atomic.Bool
	failStop   atomic.Bool
	failStart  atomic.Bool
	startHook  func()
}

func (h *testRuntimeHarness) CurrentQueue() *Queue {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.queue
}

func (h *testRuntimeHarness) CurrentBackup() *InstanceBackup {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.backupSvc
}

func (h *testRuntimeHarness) PauseScheduler()                       { h.paused.Store(true) }
func (h *testRuntimeHarness) ResumeScheduler()                      { h.paused.Store(false) }
func (h *testRuntimeHarness) DrainBackground(context.Context) error { return nil }
func (h *testRuntimeHarness) HasActiveWork(bool) bool               { return h.activeWork.Load() }

func (h *testRuntimeHarness) StopRuntime(context.Context) error {
	if h.failStop.Load() {
		return errors.New("simulated runtime stop failure")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.queue != nil {
		err := h.queue.Close()
		h.queue = nil
		h.backupSvc = nil
		return err
	}
	return nil
}

func (h *testRuntimeHarness) StartRuntime(ctx context.Context) error {
	if h.startHook != nil {
		h.startHook()
	}
	if h.failStart.Load() {
		return errors.New("simulated runtime start failure")
	}
	q, err := OpenQueue(ctx, h.dir)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.queue = q
	h.backupSvc = NewInstanceBackup(q, InstanceBackupOptions{})
	h.mu.Unlock()
	return nil
}

func TestOnlineRestoreLifecycleMaintenanceRollbackFailClosedAndCrashRecovery(t *testing.T) {
	t.Run("current", func(t *testing.T) { testOnlineRestore(t, true) })
	t.Run("upgrade", func(t *testing.T) {
		requireDBMate(t)
		testOnlineRestore(t, false)
	})
}

func requireDBMate(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("dbmate"); err != nil {
		t.Skip("requires dbmate for real migration tests")
	}
}

func testOnlineRestore(t *testing.T, current bool) {
	ctx := t.Context()
	dir, _ := schemaFixture(t, current)
	q0, err := OpenQueue(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q0.Close() })
	want := backup.Current
	if !current {
		want = backup.Upgrade
	}
	adminToken := fixtureApprover(t, q0)
	execQueue(t, q0, "INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.timezone','Asia/Shanghai',datetime('now'))")
	seedIntentFixtures(t, q0)
	// Clear running/needs_attention deploy tasks before taking clean snapshot (keep queued approval_pending 501 & fetch 503).
	execQueue(t, q0, "UPDATE tasks SET state='queued' WHERE id=502")
	svc0 := NewInstanceBackup(q0, InstanceBackupOptions{})
	snapPath, err := svc0.Create(ctx, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	snapName := filepath.Base(snapPath)

	// Mutate live DB AFTER backup so we can verify restoration actually reverts DB state.
	execQueue(t, q0, "INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.timezone','UTC',datetime('now'))")
	execQueue(t, q0, "UPDATE deployment_observations SET state='completed',outcome='succeeded' WHERE task_id=501")
	execQueue(t, q0, "UPDATE tasks SET state='succeeded',approval_pending=0 WHERE id=501")
	if err := q0.Close(); err != nil {
		t.Fatal(err)
	}

	harness := &testRuntimeHarness{dir: dir}
	restore := NewOnlineRestore(filepath.Join(dir, "releases.db"), harness, nil)
	if err := restore.Open(ctx); err != nil {
		t.Fatalf("OnlineRestore.Open failed: %v", err)
	}
	defer restore.Close(ctx)

	// Verify dynamic Gin router mounts all 11 /api/backups routes with maintenance middleware cleanly.
	r := gin.New()
	r.Use(controller.RestoreMaintenanceMiddleware(restore, ""))
	dynamicAccess := identity.Access{
		Reader: dynamicSessionReader{harness: harness},
		KeyFunc: func() []byte {
			if q := harness.CurrentQueue(); q != nil {
				return q.JWTKey()
			}
			return nil
		},
	}
	r.GET("/api/health/live", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })
	controller.RegisterBackups(r, func() controller.BackupService {
		b := harness.CurrentBackup()
		if b == nil {
			return nil
		}
		return b
	}, restore, dynamicAccess)

	doReq := func(method, path, bearer, restoreTok string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "http://fixture"+path, bytes.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if restoreTok != "" {
			req.Header.Set("X-Restore-Token", restoreTok)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Upload the ZIP under a new name and restore the imported copy through the API.
	upload, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/backups/import", bytes.NewReader(upload))
	req.Header.Set("Content-Type", "application/zip")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var imported backup.Entry
	if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &imported) != nil || imported.AppVersion == nil || *imported.AppVersion != backup.AppVersion || imported.Compatibility != want || imported.Name == snapName {
		t.Fatalf("unexpected upload response: %d %s", rec.Code, rec.Body.String())
	}
	snapName = imported.Name
	snapPath = filepath.Join(filepath.Dir(snapPath), snapName)
	if !current {
		t.Run("migration failure before maintenance", func(t *testing.T) {
			t.Setenv("PATH", t.TempDir())
			failed := doReq("POST", "/api/backups/"+snapName+"/restore-plan", adminToken, "", nil)
			if failed.Code != 422 || !strings.Contains(failed.Body.String(), "backup_migration_failed") || restore.IsMaintenanceOrClosing() {
				t.Fatalf("unexpected migration rejection: %d %s", failed.Code, failed.Body.String())
			}
			eqQuery(t, harness.CurrentQueue(), "UTC", "SELECT value FROM settings WHERE key='system.timezone'")
		})
	}
	if stored, err := os.ReadFile(snapPath); err != nil || !bytes.Equal(stored, upload) {
		t.Fatal("import or preflight rewrote the original archive")
	}

	// 1. Preview creates plan and pins archive (in_use=true, cannot delete).
	recPlan := doReq("POST", "/api/backups/"+snapName+"/restore-plan", adminToken, "", nil)
	if recPlan.Code != 200 || recPlan.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("restore-plan failed: %d %s", recPlan.Code, recPlan.Body.String())
	}
	var planResp backup.RestorePlanResponse
	_ = json.Unmarshal(recPlan.Body.Bytes(), &planResp)
	if planResp.ID == "" || planResp.Fingerprint == "" || planResp.MutationPerformed || planResp.AppVersion == nil || *planResp.AppVersion != backup.AppVersion || planResp.Compatibility != want {
		t.Fatalf("unexpected plan: %+v", planResp)
	}
	recDelPinned := doReq("DELETE", "/api/backups/"+snapName, adminToken, "", map[string]any{"confirm_name": snapName})
	if recDelPinned.Code != 409 || !strings.Contains(recDelPinned.Body.String(), "backup_in_use") {
		t.Fatalf("pinned archive delete expected 409 backup_in_use, got %d %s", recDelPinned.Code, recDelPinned.Body.String())
	}

	// 2. Unresolved deploy task in running/needs_attention blocks Begin with 409 restore_unresolved_deployment.
	execQueue(t, harness.CurrentQueue(), "UPDATE tasks SET state='needs_attention' WHERE id=502")
	recUnres := doReq("POST", "/api/backups/"+snapName+"/restore", adminToken, "", map[string]any{
		"plan_id":             planResp.ID,
		"fingerprint":         planResp.Fingerprint,
		"confirm_name":        snapName,
		"data_loss_confirmed": true,
	})
	if recUnres.Code != 409 || !strings.Contains(recUnres.Body.String(), "restore_unresolved_deployment") {
		t.Fatalf("expected 409 restore_unresolved_deployment, got %d %s", recUnres.Code, recUnres.Body.String())
	}
	execQueue(t, harness.CurrentQueue(), "UPDATE tasks SET state='queued' WHERE id=502")

	// 3. Pause inside StartRuntime so we can probe maintenance middleware while restore is in-flight.
	inMaint := make(chan struct{})
	releaseStart := make(chan struct{})
	var hookedOnce sync.Once
	harness.startHook = func() {
		hookedOnce.Do(func() {
			close(inMaint)
			<-releaseStart
		})
	}

	recBegin := doReq("POST", "/api/backups/"+snapName+"/restore", adminToken, "", map[string]any{
		"plan_id":             planResp.ID,
		"fingerprint":         planResp.Fingerprint,
		"confirm_name":        snapName,
		"data_loss_confirmed": true,
	})
	if recBegin.Code != 202 || recBegin.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("begin restore failed: %d %s", recBegin.Code, recBegin.Body.String())
	}
	var beginResp backup.RestoreBeginResponse
	_ = json.Unmarshal(recBegin.Body.Bytes(), &beginResp)

	<-inMaint
	// Maintenance middleware must return 503 + Retry-After:3 on normal routes, while allowing restore-status.
	recBlocked := doReq("GET", "/api/health/live", "", "", nil)
	if recBlocked.Code != 503 || recBlocked.Header().Get("Retry-After") != "3" || !strings.Contains(recBlocked.Body.String(), "restore_maintenance") {
		t.Fatalf("maintenance middleware failed to block normal route: %d %q %s", recBlocked.Code, recBlocked.Header().Get("Retry-After"), recBlocked.Body.String())
	}
	// Wrong token on restore-status -> 404.
	if recBad := doReq("GET", "/api/backups/restore-status/"+beginResp.ID, "", "wrong-token", nil); recBad.Code != 404 {
		t.Fatalf("expected 404 for wrong restore token, got %d", recBad.Code)
	}
	// Valid token on restore-status -> 200 running.
	recStRun := doReq("GET", "/api/backups/restore-status/"+beginResp.ID, "", beginResp.Token, nil)
	if recStRun.Code != 200 || !strings.Contains(recStRun.Body.String(), "\"running\"") {
		t.Fatalf("restore-status during maintenance failed: %d %s", recStRun.Code, recStRun.Body.String())
	}

	close(releaseStart)
	restore.WaitFinished()
	harness.startHook = nil

	// 4. Succeeded: restore-status works with capability token even though old admin session is now wiped (401).
	recStDone := doReq("GET", "/api/backups/restore-status/"+beginResp.ID, "", beginResp.Token, nil)
	if recStDone.Code != 200 || !strings.Contains(recStDone.Body.String(), "\"succeeded\"") || !strings.Contains(recStDone.Body.String(), "\"review_required\":true") {
		t.Fatalf("restore-status after finish failed: %d %s", recStDone.Code, recStDone.Body.String())
	}
	if recOldSess := doReq("GET", "/api/backups", adminToken, "", nil); recOldSess.Code != 401 {
		t.Fatalf("old session must be invalidated after restore, got %d", recOldSess.Code)
	}
	if harness.CurrentQueue().legacy {
		t.Fatal("online restore installed a legacy database")
	}
	eqQuery(t, harness.CurrentQueue(), "c", `SELECT d.name FROM deployment_environments d JOIN executors e ON e.deployment_environment_id=d.id
		JOIN deployment_observations o ON o.executor_id=e.id WHERE o.task_id=501 AND d.id=json_extract(o.executor_config,'$.deployment_environment_id')
		AND json_type(o.executor_config,'$.runtime_connection_id') IS NULL
		AND e.deployment_environment_type=json_extract(o.executor_config,'$.deployment_environment_type')
		AND json_type(o.executor_config,'$.runtime_type') IS NULL`)
	eqQuery(t, harness.CurrentQueue(), "docker", `SELECT json_extract(payload,'$.deployment_environment_type') FROM executor_notification_intents WHERE run_id=20 AND json_type(payload,'$.runtime_type') IS NULL`)
	// Restored DB has Asia/Shanghai again, fetch task 503 was ALSO cancelled, and scheduler stays paused until review.
	var tz string
	if err := harness.CurrentQueue().db.QueryRow("SELECT value FROM settings WHERE key='system.timezone'").Scan(&tz); err != nil || tz != "Asia/Shanghai" {
		t.Fatalf("expected restored timezone Asia/Shanghai, got %q %v", tz, err)
	}
	var fetchState string
	if err := harness.CurrentQueue().db.QueryRow("SELECT state FROM tasks WHERE id=503").Scan(&fetchState); err != nil || fetchState != "cancelled" {
		t.Fatalf("online restore must also cancel queued fetch tasks, got %q %v", fetchState, err)
	}
	if !harness.paused.Load() {
		t.Fatalf("scheduler must stay paused until restore-review")
	}

	// Mint fresh admin session after restore; download safety backup & complete restore-review.
	execQueue(t, harness.CurrentQueue(), "DELETE FROM users WHERE id=77")
	newAdminTok := fixtureApprover(t, harness.CurrentQueue())
	recSafety := doReq("GET", "/api/backups/restore-safety/current/download", newAdminTok, "", nil)
	if recSafety.Code != 200 || !strings.Contains(recSafety.Header().Get("Content-Disposition"), "before-online-restore.zip") || recSafety.Body.Len() == 0 {
		t.Fatalf("safety backup download failed: %d %q len=%d", recSafety.Code, recSafety.Header().Get("Content-Disposition"), recSafety.Body.Len())
	}
	recRev := doReq("POST", "/api/backups/restore-review", newAdminTok, "", map[string]any{"reviewed": true})
	if recRev.Code != 200 || harness.paused.Load() {
		t.Fatalf("restore-review failed: %d paused=%v %s", recRev.Code, harness.paused.Load(), recRev.Body.String())
	}

	// 5. Archive tampered between preview and begin -> 409 restore_archive_changed.
	recPlan2 := doReq("POST", "/api/backups/"+snapName+"/restore-plan", newAdminTok, "", nil)
	var plan2 backup.RestorePlanResponse
	_ = json.Unmarshal(recPlan2.Body.Bytes(), &plan2)
	origSnapBytes, _ := os.ReadFile(snapPath)
	_ = os.WriteFile(snapPath, append(append([]byte{}, origSnapBytes...), 0x00), 0o600)
	recChanged := doReq("POST", "/api/backups/"+snapName+"/restore", newAdminTok, "", map[string]any{
		"plan_id":             plan2.ID,
		"fingerprint":         plan2.Fingerprint,
		"confirm_name":        snapName,
		"data_loss_confirmed": true,
	})
	if recChanged.Code != 409 || !strings.Contains(recChanged.Body.String(), "restore_archive_changed") {
		t.Fatalf("expected 409 restore_archive_changed, got %d %s", recChanged.Code, recChanged.Body.String())
	}
	_ = os.WriteFile(snapPath, origSnapBytes, 0o600)

	// 6. StartRuntime failure after switching -> automatic rollback, rolled_back=true, maintenance cleared.
	execQueue(t, harness.CurrentQueue(), "INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.timezone','Europe/Berlin',datetime('now'))")
	recPlan3 := doReq("POST", "/api/backups/"+snapName+"/restore-plan", newAdminTok, "", nil)
	var plan3 backup.RestorePlanResponse
	_ = json.Unmarshal(recPlan3.Body.Bytes(), &plan3)
	var startAttempts atomic.Int32
	harness.startHook = func() {
		if startAttempts.Add(1) == 1 {
			harness.failStart.Store(true)
		} else {
			harness.failStart.Store(false)
		}
	}
	recBegin3 := doReq("POST", "/api/backups/"+snapName+"/restore", newAdminTok, "", map[string]any{
		"plan_id":             plan3.ID,
		"fingerprint":         plan3.Fingerprint,
		"confirm_name":        snapName,
		"data_loss_confirmed": true,
	})
	var b3 backup.RestoreBeginResponse
	_ = json.Unmarshal(recBegin3.Body.Bytes(), &b3)
	restore.WaitFinished()
	harness.startHook = nil
	harness.failStart.Store(false)

	recSt3 := doReq("GET", "/api/backups/restore-status/"+b3.ID, "", b3.Token, nil)
	if recSt3.Code != 200 || !strings.Contains(recSt3.Body.String(), "\"failed\"") || !strings.Contains(recSt3.Body.String(), "\"rolled_back\":true") {
		t.Fatalf("expected failed+rolled_back=true after reload failure, got %d %s", recSt3.Code, recSt3.Body.String())
	}
	if restore.IsMaintenanceOrClosing() {
		t.Fatalf("maintenance mode should clear after clean rollback")
	}
	if err := harness.CurrentQueue().db.QueryRow("SELECT value FROM settings WHERE key='system.timezone'").Scan(&tz); err != nil || tz != "Europe/Berlin" {
		t.Fatalf("rollback did not restore original Europe/Berlin DB, got %q %v", tz, err)
	}

	// 7. StopRuntime failure -> fail-closed: state=blocked, phase=cleanup_failed, maintenance STAYS TRUE.
	recPlan4 := doReq("POST", "/api/backups/"+snapName+"/restore-plan", newAdminTok, "", nil)
	var plan4 backup.RestorePlanResponse
	_ = json.Unmarshal(recPlan4.Body.Bytes(), &plan4)
	harness.failStop.Store(true)
	recBegin4 := doReq("POST", "/api/backups/"+snapName+"/restore", newAdminTok, "", map[string]any{
		"plan_id":             plan4.ID,
		"fingerprint":         plan4.Fingerprint,
		"confirm_name":        snapName,
		"data_loss_confirmed": true,
	})
	var b4 backup.RestoreBeginResponse
	_ = json.Unmarshal(recBegin4.Body.Bytes(), &b4)
	restore.WaitFinished()
	harness.failStop.Store(false)

	recSt4 := doReq("GET", "/api/backups/restore-status/"+b4.ID, "", b4.Token, nil)
	if recSt4.Code != 200 || !strings.Contains(recSt4.Body.String(), "\"blocked\"") || !strings.Contains(recSt4.Body.String(), "restore_cleanup_failed") {
		t.Fatalf("expected blocked/restore_cleanup_failed on stop failure, got %d %s", recSt4.Code, recSt4.Body.String())
	}
	if recBlocked2 := doReq("GET", "/api/health/live", "", "", nil); recBlocked2.Code != 503 {
		t.Fatalf("fail-closed must keep maintenance 503, got %d", recBlocked2.Code)
	}

	// 8. Crash recovery during switching phase: simulate killed process with corrupted live DB and stale plan dir.
	if err := restore.Close(ctx); err != nil {
		t.Fatal(err)
	}
	files := NewRestoreFiles(filepath.Join(dir, "releases.db"))
	crashRec := &backup.RestoreReceipt{
		ID:            "crash-receipt-1",
		TokenHash:     "deadbeef",
		IssuedAt:      float64(time.Now().Unix()),
		State:         "running",
		Phase:         "switching",
		OriginalSaved: true,
	}
	if err := files.Persist(crashRec); err != nil {
		t.Fatal(err)
	}
	stalePlan := filepath.Join(files.Root, "plans", "stale-plan-dir")
	_ = os.MkdirAll(stalePlan, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "releases.db"), []byte("half-written-crash"), 0o600); err != nil {
		t.Fatal(err)
	}

	recovered, err := RecoverInterruptedRestore(filepath.Join(dir, "releases.db"))
	if err != nil || !recovered {
		t.Fatalf("RecoverInterruptedRestore failed: recovered=%v err=%v", recovered, err)
	}
	if _, err := os.Stat(stalePlan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale plans dir should be cleared on crash recovery")
	}
	recAfterCrash, err := files.LoadReceipt()
	if err != nil || recAfterCrash == nil || recAfterCrash.State != "failed" || !recAfterCrash.RolledBack || recAfterCrash.ErrorCode == nil || *recAfterCrash.ErrorCode != "restore_interrupted" {
		t.Fatalf("unexpected crash recovery receipt: %+v err=%v", recAfterCrash, err)
	}
	qAfterCrash, err := OpenQueue(ctx, dir)
	if err != nil {
		t.Fatalf("OpenQueue after crash recovery failed: %v", err)
	}
	defer qAfterCrash.Close()
	if err := qAfterCrash.db.QueryRow("SELECT value FROM settings WHERE key='system.timezone'").Scan(&tz); err != nil || tz != "Europe/Berlin" {
		t.Fatalf("crash recovery did not restore Europe/Berlin DB, got %q %v", tz, err)
	}
}

type dynamicSessionReader struct {
	harness *testRuntimeHarness
}

func (d dynamicSessionReader) PasswordResetRequired(ctx context.Context) (bool, error) {
	q := d.harness.CurrentQueue()
	if q == nil {
		return false, identity.ErrUnavailable
	}
	return sessionQueries{q.db}.PasswordResetRequired(ctx)
}

func (d dynamicSessionReader) Session(ctx context.Context, hash string) (*domainid.Session, error) {
	q := d.harness.CurrentQueue()
	if q == nil {
		return nil, identity.ErrUnavailable
	}
	return sessionQueries{q.db}.Session(ctx, hash)
}

func TestReleasedBackupAndRestoreOracle(t *testing.T) {
	dir := os.Getenv("RT_BACKUP_RESTORE_DB")
	if dir == "" {
		t.Skip("requires released backup-restore oracle")
	}
	ctx := t.Context()

	var meta struct {
		AdminToken      string         `json:"admin_token"`
		ViewerToken     string         `json:"viewer_token"`
		LegacyZip       string         `json:"legacy_zip"`
		RestoredSummary map[string]int `json:"restored_summary"`
		Cases           []struct {
			Name   string `json:"name"`
			Method string `json:"method"`
			Path   string `json:"path"`
			Auth   string `json:"auth"`
			Req    any    `json:"req"`
			Code   int    `json:"code"`
			Detail string `json:"detail"`
		} `json:"cases"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "backup_meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}

	// 1. Verify and offline-restore the real 1.1.19-generated ZIP.
	legacyZip := filepath.Join(dir, meta.LegacyZip)
	if err := VerifyArchive(ctx, legacyZip); err != nil {
		t.Fatalf("Go VerifyArchive rejected real 1.1.19 ZIP: %v", err)
	}
	restoredDir := filepath.Join(t.TempDir(), "from-1119")
	manifest, err := RestoreToNewDirectory(ctx, legacyZip, restoredDir, time.Now())
	if err != nil {
		t.Fatalf("Go RestoreToNewDirectory failed on 1.1.19 ZIP: %v", err)
	}
	if manifest.Format != 1 || manifest.Version != "1.1.19" {
		t.Fatalf("unexpected 1.1.19 manifest: %+v", manifest)
	}

	// Compare every post-restore quarantine table count with 1.1.19's own offline restore.
	qRestored, err := OpenQueue(ctx, restoredDir)
	if err != nil {
		t.Fatalf("OpenQueue on Go-restored 1.1.19 dir failed: %v", err)
	}
	defer qRestored.Close()
	gotSummary := map[string]int{}
	queries := map[string]string{
		"sessions":             "SELECT COUNT(*) FROM sessions",
		"oauth_states":         "SELECT COUNT(*) FROM oauth_states",
		"cancelled_deploy":     "SELECT COUNT(*) FROM tasks WHERE kind IN ('deploy','recover') AND state='cancelled' AND error_code='restore_review_required'",
		"cancelled_plans":      "SELECT COUNT(*) FROM deployment_plans WHERE state='cancelled'",
		"superseded_obs":       "SELECT COUNT(*) FROM deployment_observations WHERE state='completed' AND outcome='superseded'",
		"failed_runs":          "SELECT COUNT(*) FROM executor_run_history WHERE status='failed'",
		"interrupted_attempts": "SELECT COUNT(*) FROM task_attempts WHERE state='interrupted' AND error_code='restore_review_required'",
		"snapshot_claims":      "SELECT COUNT(*) FROM executor_snapshot_claims",
		"desired_pending":      "SELECT COUNT(*) FROM executor_desired_state WHERE pending=1",
		"expanded_intents":     "SELECT COUNT(*) FROM executor_notification_intents WHERE status='expanded'",
		"expanded_admissions":  "SELECT COUNT(*) FROM deployment_admission_events WHERE expanded_at IS NOT NULL",
		"ignored_refresh":      "SELECT COUNT(*) FROM source_refresh_requests WHERE state='ignored'",
		"discarded_rel_outbox": "SELECT COUNT(*) FROM release_notification_outbox WHERE status='discarded'",
		"discarded_exe_outbox": "SELECT COUNT(*) FROM executor_notification_outbox WHERE status='discarded'",
		"discarded_adm_outbox": "SELECT COUNT(*) FROM deployment_admission_notification_outbox WHERE status='discarded'",
		"review_required":      "SELECT COUNT(*) FROM settings WHERE key='restore.review_required'",
	}
	for k, sqlQ := range queries {
		var n int
		if err := qRestored.db.QueryRow(sqlQ).Scan(&n); err != nil {
			t.Fatalf("query %s failed: %v", k, err)
		}
		gotSummary[k] = n
	}
	if !reflect.DeepEqual(gotSummary, meta.RestoredSummary) {
		t.Fatalf("offline restore quarantine mismatch vs 1.1.19:\ngot:  %#v\nwant: %#v", gotSummary, meta.RestoredSummary)
	}

	// 2. Open replay DB, create a Go ZIP and export it so 1.1.19 verifies Go's ZIP in return.
	q, err := OpenQueue(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	backupDir := filepath.Join(t.TempDir(), "backups")
	svc := NewInstanceBackup(q, InstanceBackupOptions{Directory: backupDir})
	goZip, err := svc.Create(ctx, nil, false)
	if err != nil {
		t.Fatalf("Go InstanceBackup.Create failed: %v", err)
	}
	if err := backup.AtomicCopy(goZip, filepath.Join(dir, "go_created.zip")); err != nil {
		t.Fatal(err)
	}

	// 3. Replay HTTP backup management contract cases against Go controller.
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	controller.RegisterBackups(r, func() controller.BackupService { return svc }, nil, access)
	for _, tc := range meta.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			var body []byte
			if tc.Req != nil {
				body, _ = json.Marshal(tc.Req)
				body = bytes.ReplaceAll(body, []byte("__ONLY_ARCHIVE__"), []byte(filepath.Base(goZip)))
			}
			path := strings.ReplaceAll(tc.Path, "__ONLY_ARCHIVE__", filepath.Base(goZip))
			req := httptest.NewRequest(tc.Method, "http://fixture"+path, bytes.NewReader(body))
			if tc.Req != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			if tc.Auth == "admin" {
				req.Header.Set("Authorization", "Bearer "+meta.AdminToken)
			} else if tc.Auth == "viewer" {
				req.Header.Set("Authorization", "Bearer "+meta.ViewerToken)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tc.Code {
				t.Fatalf("HTTP %d want %d; body=%s", rec.Code, tc.Code, rec.Body.String())
			}
			if tc.Detail != "" {
				var errObj map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &errObj); err != nil || errObj["detail"] != tc.Detail {
					t.Fatalf("detail mismatch: got=%s want=%q", rec.Body.String(), tc.Detail)
				}
			}
		})
	}
}
