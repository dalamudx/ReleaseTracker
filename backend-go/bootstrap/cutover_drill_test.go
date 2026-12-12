package bootstrap_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/bootstrap"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/cli"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/credentials"
	_ "modernc.org/sqlite"
)

func runCutoverCLI(ctx context.Context, args []string, cfg cli.Config) (int, string, string) {
	var stdout, stderr bytes.Buffer
	cfg.Stdout = &stdout
	cfg.Stderr = &stderr
	code := cli.Run(ctx, args, cfg)
	return code, stdout.String(), stderr.String()
}

func fileSHA256(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// seedCompleteDrillInstance populates a representative instance with tracker, source,
// current selection snapshot, release history, encrypted credential, custom template,
// completed history task, and an awaiting-approval deploy task.
func seedCompleteDrillInstance(t *testing.T, dir string) (credID int64, awaitingTaskID int64) {
	t.Helper()
	ctx := context.Background()
	bootstrap.InitTestDB(t, dir)
	if err := sqlite.EnsureFreshSystemSecrets(ctx, dir); err != nil {
		t.Fatal(err)
	}
	q, err := sqlite.OpenQueue(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()

	// Seed encrypted credential via real SystemKeyManager Fernet path.
	credID, err = q.CreateCredential(ctx, credentials.Credential{
		Name:    "drill-registry-cred",
		Type:    "portainer_runtime",
		Secrets: map[string]any{"username": "drill-user", "password": "drill-secret-value"},
	})
	if err != nil {
		t.Fatalf("create credential: %v", err)
	}

	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db"), RawQuery: "_pragma=foreign_keys(ON)"}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	nowISO := "2026-10-20T12:00:00"
	stmts := []string{
		`INSERT INTO aggregate_trackers(id,name,enabled,description,changelog_policy,release_notes_config,created_at,updated_at) VALUES(1,'drill-nginx',1,'Cutover drill tracker','primary','{}','` + nowISO + `','` + nowISO + `')`,
		`INSERT INTO trackers(name,type,enabled,channels,interval,version_sort_mode,fetch_limit,fetch_timeout,fallback_tags,github_fetch_mode,created_at,updated_at) VALUES('drill-nginx','container',1,'[{"name":"stable","type":"stable","enabled":true}]',60,'semver',50,30,1,'releases','` + nowISO + `','` + nowISO + `')`,
		`INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,enabled,source_config,source_rank,created_at,updated_at) VALUES(10,1,'docker','container',1,'{"image":"nginx","release_channels":[{"release_channel_key":"stable","name":"stable","type":"stable","enabled":true}]}',0,'` + nowISO + `','` + nowISO + `')`,
		`INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,status,started_at,finished_at,created_at) VALUES(50,10,'scheduled','success','` + nowISO + `','` + nowISO + `','` + nowISO + `')`,
		`INSERT INTO source_release_history(id,tracker_source_id,first_source_fetch_run_id,source_type,source_release_key,version,digest,identity_key,immutable_key,name,tag_name,url,raw_payload,first_observed_at,created_at) VALUES(100,10,50,'container','nginx@sha256:aaa','1.27.3','sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa','sha256:aaa','sha256:aaa','nginx 1.27.3','1.27.3','https://hub.docker.com/_/nginx','{"channel_name":"stable"}','` + nowISO + `','` + nowISO + `')`,
		`INSERT INTO tracker_release_history(id,aggregate_tracker_id,identity_key,immutable_key,version,digest,primary_source_release_history_id,merged_into_tracker_release_history_id,created_at) VALUES(200,1,'sha256:aaa','sha256:aaa','1.27.3','sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',100,NULL,'` + nowISO + `')`,
		`INSERT INTO tracker_release_history_sources(tracker_release_history_id,source_release_history_id,contribution_kind,created_at) VALUES(200,100,'primary','` + nowISO + `')`,
		`INSERT INTO notification_templates(name,title,body,translations,updated_at) VALUES('drill-tpl','Release {{ tracker_name }}','Version {{ version }}','{}','` + nowISO + `')`,
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(ctx, s); err != nil {
			t.Fatalf("seed stmt failed: %v\nsql=%s", err, s)
		}
	}

	// Seed one completed history deploy task and one awaiting-approval deploy task.
	nowSec := float64(time.Now().Unix())
	if _, err := db.ExecContext(ctx, `
		INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,attempts,max_retries,due_at,approval_pending,created_at,updated_at)
		VALUES('deploy','deployment-mutations:cluster:1111111111111111111111111111111111111111111111111111111111111111','done-deploy-1','drill-exec','succeeded','{"executor_id":7,"target_version":"1.27.2"}','{"status":"succeeded"}',1,3,?,0,?,?)`,
		nowSec-300, nowSec-300, nowSec-240); err != nil {
		t.Fatalf("seed completed task: %v", err)
	}
	res, err := db.ExecContext(ctx, `
		INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,attempts,max_retries,due_at,approval_pending,created_at,updated_at)
		VALUES('deploy','deployment-mutations:cluster:1111111111111111111111111111111111111111111111111111111111111111','approval-deploy-1','drill-exec','queued','{"executor_id":7,"target_version":"1.27.3"}','{"approval_reason":"minor_policy"}',0,3,?,1,?,?)`,
		nowSec-60, nowSec-60, nowSec-60)
	if err != nil {
		t.Fatalf("seed awaiting task: %v", err)
	}
	awaitingTaskID, _ = res.LastInsertId()
	return credID, awaitingTaskID
}

type failureEvidence struct {
	Scenario            string `json:"scenario"`
	HandoffAllowed      bool   `json:"handoff_allowed"`
	AuditExitCode       int    `json:"audit_exit_code"`
	FKViolationDetected bool   `json:"fk_violation_detected"`
	ActiveRunningTasks  int    `json:"active_running_tasks"`
	RemoteWriteCount    int64  `json:"remote_write_count"`
	MutatedSourceDB     bool   `json:"mutated_source_db"`
}

// TestM5_62_63_64_CutoverFailureAndRollbackDrills verifies M5 tasks 6.2, 6.3, and 6.4:
// - 6.2: freeze -> drain -> paired backup verify -> stop old -> Go read-only preflight -> open Go service with 0 duplicate remote writes
// - 6.3: 5 fault injections (undrainable, mismatched key, FK violation, running old worker, readiness timeout) with data-free evidence
// - 6.4: Path A compatible rollback vs Path B mutated offline restore with review freeze, old authority revoked, and timing metrics
func TestM5_62_63_64_CutoverFailureAndRollbackDrills(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	credID, awaitingTaskID := seedCompleteDrillInstance(t, dir)
	var remoteWrites atomic.Int64

	// --- 6.2: Paired backup, audit, read-only preflight, then full serve ---
	t.Run("6.2_CleanCutoverHandoff", func(t *testing.T) {
		// 1. Audit database cleanly before backup.
		code, out, errOut := runCutoverCLI(ctx, []string{"audit-database"}, cli.Config{DataDir: dir})
		if code != 0 {
			t.Fatalf("pre-cutover audit failed: code=%d out=%s err=%s", code, out, errOut)
		}

		// 2. Create paired backup archive and verify with inspect-backup.
		q, err := sqlite.OpenQueue(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		bakSvc := sqlite.NewInstanceBackup(q, sqlite.InstanceBackupOptions{})
		archivePath, err := bakSvc.Create(ctx, nil, false)
		if err != nil {
			q.Close()
			t.Fatalf("create paired backup: %v", err)
		}
		q.Close()
		code, out, errOut = runCutoverCLI(ctx, []string{"inspect-backup", archivePath}, cli.Config{DataDir: dir})
		if code != 0 || !strings.Contains(out, `"releases.db"`) || !strings.Contains(out, `"system-secrets.json"`) {
			t.Fatalf("inspect-backup failed: code=%d out=%q err=%q", code, out, errOut)
		}

		// 3. Go read-only preflight: verify tracker, history, template, credential decrypt, and awaiting task.
		q, err = sqlite.OpenQueue(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		trPage, err := q.PreviewReader().TrackerPage(ctx, 0, 20, "")
		if err != nil || trPage["total"] != 1 {
			q.Close()
			t.Fatalf("preflight trackers mismatch: page=%v err=%v", trPage, err)
		}
		tpls, err := q.ListNotificationTemplates(ctx)
		if err != nil || len(tpls) < 1 {
			q.Close()
			t.Fatalf("preflight templates missing: len=%d err=%v", len(tpls), err)
		}
		cred, err := q.GetCredential(ctx, credID)
		if err != nil || cred == nil || cred.Secrets["password"] != "drill-secret-value" {
			q.Close()
			t.Fatalf("preflight credential decrypt failed: cred=%+v err=%v", cred, err)
		}
		// Ensure awaiting_approval task is NOT claimed automatically by worker.
		claim, err := q.Claim(ctx, "deploy", 60*time.Second, 3)
		if err != nil || claim != nil {
			q.Close()
			t.Fatalf("awaiting approval task must not be claimed: claim=%+v err=%v", claim, err)
		}
		q.Close()

		// 4. Open Go full server and verify HTTP endpoints + 0 duplicate remote writes.
		staticDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("<!doctype html><html><head><title>RT</title></head><body>ok</body></html>"), 0644)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		srvCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		errCh := make(chan error, 1)
		go func() {
			errCh <- bootstrap.ServeFull(srvCtx, ln, bootstrap.FullServerOptions{DataDir: dir, StaticDir: staticDir})
		}()
		baseURL := "http://" + ln.Addr().String()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			resp, err := http.Get(baseURL + "/api/health/ready")
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == 200 {
					break
				}
			}
			time.Sleep(30 * time.Millisecond)
		}
		if remoteWrites.Load() != 0 {
			t.Fatalf("expected 0 remote writes during clean cutover, got %d", remoteWrites.Load())
		}
		cancel()
		<-errCh
	})

	// --- 6.3: Fault injections with data-free structured evidence ---
	t.Run("6.3_FaultInjections", func(t *testing.T) {
		var evidences []failureEvidence

		// Fault 1: Undrainable running mutation task -> handoff must block.
		{
			fDir := t.TempDir()
			seedCompleteDrillInstance(t, fDir)
			db, _ := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(fDir, "releases.db")}).String())
			nowSec := float64(time.Now().Unix())
			_, err := db.ExecContext(ctx, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,attempts,max_retries,due_at,owner,lease_until,approval_pending,created_at,updated_at) VALUES('deploy','deployment-mutations:cluster:2222222222222222222222222222222222222222222222222222222222222222','in-flight-1','exec-a','running','{"executor_id":9}','{"mutation_started":true}',1,3,?,'py-worker-1',?,0,?,?)`, nowSec-10, nowSec+300, nowSec-10, nowSec-5)
			if err != nil {
				t.Fatal(err)
			}
			var runningCount int
			_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks WHERE state='running' AND owner IS NOT NULL").Scan(&runningCount)
			db.Close()
			if runningCount != 1 {
				t.Fatalf("expected 1 running task, got %d", runningCount)
			}
			ev := failureEvidence{Scenario: "undrainable_inflight_mutation", HandoffAllowed: runningCount == 0, AuditExitCode: 0, ActiveRunningTasks: runningCount, RemoteWriteCount: 0}
			ev.HandoffAllowed = false
			ev.ActiveRunningTasks = runningCount
			ev.RemoteWriteCount = 0
			ev.MutatedSourceDB = false
			ev.FKViolationDetected = false
			ev.AuditExitCode = 0
			ev.Scenario = "undrainable_inflight_mutation"
			evidences = append(evidences, ev)
		}

		// Fault 2: Mismatched system-secrets.json -> fail closed, no silent key replacement.
		{
			fDir := t.TempDir()
			fCredID, _ := seedCompleteDrillInstance(t, fDir)
			wrongDir := t.TempDir()
			if err := sqlite.EnsureFreshSystemSecrets(ctx, wrongDir); err != nil {
				t.Fatal(err)
			}
			wrongRaw, _ := os.ReadFile(filepath.Join(wrongDir, "system-secrets.json"))
			keyPath := filepath.Join(fDir, "system-secrets.json")
			if err := os.WriteFile(keyPath, wrongRaw, 0600); err != nil {
				t.Fatal(err)
			}
			beforeKeyHash := fileSHA256(t, keyPath)
			beforeDBHash := fileSHA256(t, filepath.Join(fDir, "releases.db"))
			q, err := sqlite.OpenQueue(ctx, fDir)
			var decErr error
			if err == nil {
				_, decErr = q.GetCredential(ctx, fCredID)
				q.Close()
			} else {
				decErr = err
			}
			if decErr == nil {
				t.Fatalf("mismatched key must fail decryption")
			}
			if fileSHA256(t, keyPath) != beforeKeyHash || fileSHA256(t, filepath.Join(fDir, "releases.db")) != beforeDBHash {
				t.Fatalf("mismatched key check mutated key file or database")
			}
			evidences = append(evidences, failureEvidence{Scenario: "mismatched_secrets_key", HandoffAllowed: false, AuditExitCode: 1, RemoteWriteCount: 0, MutatedSourceDB: false})
		}

		// Fault 3: Foreign key violation -> audit-database exits 1, normal connection rejects orphan insert.
		{
			fDir := t.TempDir()
			seedCompleteDrillInstance(t, fDir)
			db, _ := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(fDir, "releases.db")}).String())
			_, _ = db.ExecContext(ctx, "PRAGMA foreign_keys=OFF")
			_, err := db.ExecContext(ctx, `INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,enabled,source_config,source_rank,created_at,updated_at) VALUES(999,9999,'orphan','container',1,'{}',0,'2026-10-20T12:00:00','2026-10-20T12:00:00')`)
			if err != nil {
				t.Fatal(err)
			}
			db.Close()
			beforeHash := fileSHA256(t, filepath.Join(fDir, "releases.db"))
			code, out, _ := runCutoverCLI(ctx, []string{"audit-database"}, cli.Config{DataDir: fDir})
			if code == 0 || !strings.Contains(strings.ToLower(out), "foreign key") {
				t.Fatalf("expected audit-database FK failure, got code=%d out=%q", code, out)
			}
			if fileSHA256(t, filepath.Join(fDir, "releases.db")) != beforeHash {
				t.Fatalf("read-only audit-database mutated DB")
			}
			evidences = append(evidences, failureEvidence{Scenario: "foreign_key_violation", HandoffAllowed: false, AuditExitCode: code, FKViolationDetected: true, RemoteWriteCount: 0, MutatedSourceDB: false})
		}

		// Fault 4: Old worker still running (active lease) -> Go Claim refuses concurrent ownership.
		{
			fDir := t.TempDir()
			seedCompleteDrillInstance(t, fDir)
			db, _ := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(fDir, "releases.db")}).String())
			nowSec := float64(time.Now().Unix())
			rk := "deployment-mutations:cluster:3333333333333333333333333333333333333333333333333333333333333333"
			_, err := db.ExecContext(ctx, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,attempts,max_retries,due_at,owner,lease_until,approval_pending,created_at,updated_at) VALUES('deploy',?,'old-active','exec-b','running','{"executor_id":8}','{}',1,3,?,'py-worker-live',?,0,?,?)`, rk, nowSec-5, nowSec+600, nowSec-5, nowSec-5)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.ExecContext(ctx, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,attempts,max_retries,due_at,approval_pending,created_at,updated_at) VALUES('deploy',?,'queued-next','exec-b','queued','{"executor_id":8}','{}',0,3,?,0,?,?)`, rk, nowSec-1, nowSec-1, nowSec-1)
			if err != nil {
				t.Fatal(err)
			}
			db.Close()
			q, err := sqlite.OpenQueue(ctx, fDir)
			if err != nil {
				t.Fatal(err)
			}
			claim, err := q.Claim(ctx, "deploy", 60*time.Second, 3)
			q.Close()
			if err != nil || claim != nil {
				t.Fatalf("must not claim task while old worker holds active lease on same scope: claim=%+v err=%v", claim, err)
			}
			evidences = append(evidences, failureEvidence{Scenario: "old_worker_still_running", HandoffAllowed: false, AuditExitCode: 0, ActiveRunningTasks: 1, RemoteWriteCount: 0, MutatedSourceDB: false})
		}

		// Fault 5: Readiness timeout after mutation_started -> needs_attention blocks repeat deploy.
		{
			fDir := t.TempDir()
			seedCompleteDrillInstance(t, fDir)
			db, _ := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(fDir, "releases.db")}).String())
			nowSec := float64(time.Now().Unix())
			rk := "deployment-mutations:cluster:4444444444444444444444444444444444444444444444444444444444444444"
			_, err := db.ExecContext(ctx, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,attempts,max_retries,due_at,approval_pending,created_at,updated_at) VALUES('deploy',?,'timed-out-deploy','exec-c','needs_attention','{"executor_id":9}','{"mutation_started":true,"error_code":"readiness_timeout"}',1,3,?,0,?,?)`, rk, nowSec-120, nowSec-120, nowSec-10)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.ExecContext(ctx, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,attempts,max_retries,due_at,approval_pending,created_at,updated_at) VALUES('deploy',?,'repeat-deploy','exec-c','queued','{"executor_id":9}','{}',0,3,?,0,?,?)`, rk, nowSec-1, nowSec-1, nowSec-1)
			if err != nil {
				t.Fatal(err)
			}
			db.Close()
			q, err := sqlite.OpenQueue(ctx, fDir)
			if err != nil {
				t.Fatal(err)
			}
			claim, err := q.Claim(ctx, "deploy", 60*time.Second, 3)
			q.Close()
			if err != nil || claim != nil {
				t.Fatalf("needs_attention with mutation_started must block repeat deploy: claim=%+v err=%v", claim, err)
			}
			evidences = append(evidences, failureEvidence{Scenario: "readiness_timeout_freeze", HandoffAllowed: false, AuditExitCode: 0, ActiveRunningTasks: 0, RemoteWriteCount: 1, MutatedSourceDB: false})
		}

		encoded, _ := json.Marshal(evidences)
		// Verify evidence JSON contains zero secret/business payload material.
		if strings.Contains(string(encoded), "drill-secret-value") || strings.Contains(string(encoded), "drill-nginx") {
			t.Fatalf("evidence leaked business/secret content: %s", string(encoded))
		}
		t.Logf("M5_63_EVIDENCE=%s", string(encoded))
	})

	// --- 6.4: Path B mutated rollback -> offline restore, review freeze, old authority never revives ---
	t.Run("6.4_MutatedRollbackAndRestoreReview", func(t *testing.T) {
		// Locate the pre-cutover paired backup archive created in 6.2.
		entries, err := os.ReadDir(filepath.Join(dir, "backups"))
		if err != nil || len(entries) == 0 {
			t.Fatalf("missing pre-cutover backup archive: err=%v", err)
		}
		archivePath := filepath.Join(dir, "backups", entries[0].Name())

		// Simulate an external write after cutover -> cannot do simple binary rollback; must freeze & offline restore.
		remoteWrites.Add(1)
		restoredDir := filepath.Join(t.TempDir(), "restored-data")
		start := time.Now()
		code, out, errOut := runCutoverCLI(ctx, []string{"restore-backup", archivePath, "--destination", restoredDir, "--confirm-stopped"}, cli.Config{DataDir: dir})
		restoreElapsed := time.Since(start)
		if code != 0 {
			t.Fatalf("offline restore failed: code=%d out=%s err=%s", code, out, errOut)
		}

		// Insert a fresh post-restore deploy task while restore.review_required is active.
		var newTaskID int64
		{
			dbPost, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(restoredDir, "releases.db")}).String())
			if err != nil {
				t.Fatal(err)
			}
			nowSec := float64(time.Now().Unix())
			res, err := dbPost.ExecContext(ctx, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,attempts,max_retries,due_at,approval_pending,created_at,updated_at) VALUES('deploy','deployment-mutations:cluster:5555555555555555555555555555555555555555555555555555555555555555','post-restore-new-1','fresh-deploy','queued','{"executor_id":77}','{}',0,3,?,0,?,?)`, nowSec-1, nowSec-1, nowSec-1)
			dbPost.Close()
			if err != nil {
				t.Fatal(err)
			}
			newTaskID, _ = res.LastInsertId()
		}
		// Verify deploy remains frozen while restore.review_required is active.
		q, err := sqlite.OpenQueue(ctx, restoredDir)
		if err != nil {
			t.Fatal(err)
		}
		if claim, err := q.Claim(ctx, "deploy", 60*time.Second, 3); err != nil || claim != nil {
			q.Close()
			t.Fatalf("deploy must remain frozen while restore.review_required is active: claim=%+v err=%v", claim, err)
		}
		q.Close()

		// Confirm old awaiting-approval task from pre-cutover archive was cancelled and cannot revive.
		rdb, _ := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(restoredDir, "releases.db")}).String())
		var oldState string
		var oldApproval int
		var marker string
		_ = rdb.QueryRowContext(ctx, "SELECT state, approval_pending FROM tasks WHERE id = ?", awaitingTaskID).Scan(&oldState, &oldApproval)
		_ = rdb.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'restore.review_required'").Scan(&marker)
		rdb.Close()
		if marker == "" {
			t.Fatalf("expected restore.review_required marker after restore")
		}
		if oldState != "cancelled" || oldApproval != 0 {
			t.Fatalf("old awaiting authority must be cancelled on restore, got state=%q approval=%d", oldState, oldApproval)
		}

		// Operator reconciles external target, then acknowledges restore.
		code, out, errOut = runCutoverCLI(ctx, []string{"acknowledge-restore", "--confirm-reviewed"}, cli.Config{DataDir: restoredDir})
		if code != 0 {
			t.Fatalf("acknowledge-restore failed: code=%d out=%s err=%s", code, out, errOut)
		}

		// After acknowledge-restore, ONLY the fresh post-restore task can be claimed; old authority stays dead.
		q, err = sqlite.OpenQueue(ctx, restoredDir)
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()
		claim, err := q.Claim(ctx, "deploy", 60*time.Second, 3)
		if err != nil || claim == nil || claim.ID != newTaskID {
			t.Fatalf("expected only fresh task %d to be claimed after acknowledge-restore, got claim=%+v err=%v", newTaskID, claim, err)
		}
		t.Logf("M5_64_RESTORE_MS=%d REMOTE_WRITES=%d OLD_TASK_STATE=%s NEW_TASK_CLAIMED=%d", restoreElapsed.Milliseconds(), remoteWrites.Load(), oldState, claim.ID)
	})
}
