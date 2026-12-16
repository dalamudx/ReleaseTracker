package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

func assertFKEnabled(t *testing.T, q *Queue) {
	t.Helper()
	var fk int
	if err := q.db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("expected PRAGMA foreign_keys=1, got %d err=%v", fk, err)
	}
}

func TestFKOnRetentionCleanupProtectionAndNotificationDedupe(t *testing.T) {
	ctx := t.Context()
	q, dir := newTestQueue(t)
	assertFKEnabled(t, q)
	adminTok := fixtureApprover(t, q)

	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	q.now = func() time.Time { return now }
	oldISO := now.AddDate(0, 0, -120).Format("2006-01-02T15:04:05")
	recentISO := now.AddDate(0, 0, -5).Format("2006-01-02T15:04:05")
	nowTS := float64(now.Unix())

	// Seed full legal parent chain (FK=ON): tracker -> 2 sources -> fetch runs -> releases + aliases + observations,
	// deployment_environment -> executor -> runs -> snapshots + claims, notifier -> outboxes.
	execQueue(t, q, `
		INSERT INTO aggregate_trackers(id,name,enabled,description,changelog_policy,release_notes_config,created_at,updated_at)
		VALUES(1,'app',1,'App','primary','{}',?,?);
		INSERT INTO trackers(name,type,enabled,channels,interval,version_sort_mode,fetch_limit,fetch_timeout,fallback_tags,github_fetch_mode,created_at,updated_at)
		VALUES('app','container',1,'[{"name":"stable","type":"stable","enabled":true}]',60,'semver',50,30,1,'releases',?,?);
		INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,enabled,source_config,source_rank,created_at,updated_at)
		VALUES(10,1,'primary','container',1,'{"image":"nginx","release_channels":[{"name":"stable","type":"stable","enabled":true}]}',0,?,?),
		      (11,1,'extra','github',1,'{"repo":"o/r"}',1,?,?);
		UPDATE aggregate_trackers SET primary_changelog_source_id=10 WHERE id=1;

		INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at)
		VALUES(1,'local','docker','{}',?,?);
		INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at)
		VALUES(1,'ex','docker',1,'app',1,'immediate','{}',?,?);
		INSERT INTO executor_service_bindings(id,executor_id,service,tracker_source_id,channel_name,created_at,updated_at)
		VALUES(1,1,'web',10,'stable',?,?);
		INSERT INTO notifiers(id,name,type,url,events,enabled,created_at,updated_at)
		VALUES(1,'hook','webhook','https://example.test/h','["new_release","executor_run_success","executor_approval_required"]',1,?,?);
	`, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO)

	execQueue(t, q, `
		INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,status,started_at,finished_at,created_at) VALUES
		(100,10,'scheduled','success',?,?,?),
		(101,10,'scheduled','success',?,?,?),
		(102,10,'scheduled','success',?,?,?),
		(103,10,'webhook','success',?,?,?),
		(104,11,'scheduled','success',?,?,?),
		(105,10,'scheduled','success',?,?,?);

		INSERT INTO source_release_history(id,tracker_source_id,first_source_fetch_run_id,source_type,source_release_key,version,digest,identity_key,immutable_key,name,tag_name,published_at,url,raw_payload,first_observed_at,created_at) VALUES
		(201,10,101,'container','nginx@sha256:aaa','1.0.0','sha256:aaa','sha256:aaa','sha256:aaa','1.0.0','1.0.0',?,'https://registry.invalid','{"channel_name":"stable"}',?,?),
		(202,10,101,'container','nginx@sha256:bbb','1.0.1','sha256:bbb','sha256:bbb','sha256:bbb','1.0.1','1.0.1',?,'https://registry.invalid','{"channel_name":"stable"}',?,?),
		(203,10,101,'container','nginx@sha256:ccc','1.0.2','sha256:ccc','sha256:ccc','sha256:ccc','1.0.2','1.0.2',?,'https://registry.invalid','{"channel_name":"stable"}',?,?),
		(204,11,104,'github','o/r#v1.0.0','1.0.0','','git:v1','git:v1','v1.0.0','v1.0.0',?,'https://github.invalid','{}',?,?),
		(205,10,101,'container','nginx@sha256:ddd','1.0.1-obs','sha256:ddd','sha256:ddd','sha256:ddd','1.0.1-obs','1.0.1-obs',?,'https://registry.invalid','{"channel_name":"stable"}',?,?);

		INSERT INTO source_release_aliases(id,source_release_history_id,tracker_source_id,alias,normalized_alias,channel_name,first_source_fetch_run_id,last_source_fetch_run_id,first_observed_at,last_observed_at,created_at,updated_at) VALUES
		(301,201,10,'1.0.0','1.0.0','stable',101,102,?,?,?,?),
		(302,202,10,'1.0.1','1.0.1','stable',101,101,?,?,?,?),
		(303,203,10,'1.0.2','1.0.2','stable',105,105,?,?,?,?);

		INSERT INTO source_release_run_observations(source_fetch_run_id,source_release_history_id,observed_at,created_at) VALUES
		(100,201,?,?),(101,201,?,?),(101,202,?,?),(105,203,?,?),(105,205,?,?);
		INSERT INTO source_release_alias_run_observations(source_fetch_run_id,source_release_alias_id,observed_at,created_at) VALUES
		(100,301,?,?),(102,301,?,?);

		INSERT INTO repository_webhooks(id,tracker_source_id,provider,enabled,auth_mode,secret,config,source_identity,generation,created_at,updated_at)
		VALUES('wh-1',10,'github',1,'hmac','s','{}','img:nginx',1,?,?);
		INSERT INTO webhook_deliveries(id,webhook_id,delivery_key,payload_hash,summary,state,received_at)
		VALUES(1,'wh-1','d1','h1','{}','accepted',?);
		INSERT INTO source_refresh_requests(delivery_id,tracker_source_id,webhook_generation,source_identity,state,due_at,source_fetch_run_id)
		VALUES(1,10,1,'img:nginx','completed',?,103);
	`,
		oldISO, oldISO, oldISO,
		oldISO, oldISO, oldISO,
		oldISO, oldISO, oldISO,
		oldISO, oldISO, oldISO,
		oldISO, oldISO, oldISO,
		recentISO, recentISO, recentISO,
		oldISO, oldISO, oldISO,
		oldISO, oldISO, oldISO,
		recentISO, recentISO, recentISO,
		oldISO, oldISO, oldISO,
		oldISO, oldISO, oldISO,
		oldISO, oldISO, oldISO, oldISO,
		oldISO, oldISO, oldISO, oldISO,
		recentISO, recentISO, recentISO, recentISO,
		oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, recentISO, recentISO, recentISO, recentISO,
		oldISO, oldISO, oldISO, oldISO,
		nowTS, nowTS, nowTS, nowTS,
	)

	execQueue(t, q, `
		INSERT INTO tracker_release_history(id,aggregate_tracker_id,identity_key,immutable_key,version,digest,primary_source_release_history_id,merged_into_tracker_release_history_id,created_at) VALUES
		(401,1,'sha256:aaa','sha256:aaa','1.0.0','sha256:aaa',201,NULL,?),
		(402,1,'sha256:bbb','sha256:bbb','1.0.1','sha256:bbb',202,NULL,?),
		(403,1,'sha256:ccc','sha256:ccc','1.0.2','sha256:ccc',203,NULL,?),
		(404,1,'sha256:m1','sha256:m1','1.0.0-rc1','sha256:m1',201,401,?),
		(405,1,'sha256:m2','sha256:m2','1.0.2-rc1','sha256:m2',203,403,?),
		(406,1,'sha256:ddd','sha256:ddd','1.0.1-obs','sha256:ddd',205,NULL,?);
		INSERT INTO tracker_release_history_sources(tracker_release_history_id,source_release_history_id,contribution_kind,created_at) VALUES
		(401,201,'primary',?),(402,202,'primary',?),(403,203,'primary',?),(404,201,'primary',?),(405,203,'primary',?),(406,205,'primary',?);

		INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES
		(501,'deploy','rk1','dk1','ex','queued','{"executor_id":1,"image":"nginx:1.0.0@sha256:aaa","tracker_release_history_id":404}',NULL,0,0,1,0,?,?),
		(502,'deploy','rk2','dk2','ex','succeeded','{"executor_id":1}','{"run_id":602}',0,1,0,0,?,?);
		INSERT INTO task_triggers(task_id,trigger_mode,trigger_key,created_at) VALUES(501,'manual','tk-keep',?);
	`,
		oldISO, oldISO, recentISO, oldISO, recentISO, oldISO,
		oldISO, oldISO, recentISO, oldISO, recentISO, oldISO,
		nowTS, nowTS, nowTS, nowTS, nowTS,
	)

	execQueue(t, q, `
		INSERT INTO executor_run_history(id,executor_id,from_version,to_version,status,started_at,created_at) VALUES
		(601,1,'0.9','1.0','success',?,?),
		(602,1,'1.0','1.1','success',?,?),
		(603,1,'1.1','1.2','success',?,?),
		(604,1,'1.2','1.3','failed',?,?),
		(605,1,'1.3','1.4','success',?,?);

		INSERT INTO executor_snapshots(id,executor_id,snapshot_data,trigger,executor_run_id,locked,created_at,updated_at) VALUES
		(701,1,'{}','pre_update',NULL,0,?,?),
		(702,1,'{}','pre_update',NULL,1,?,?),
		(703,1,'{}','pre_update',604,0,?,?),
		(704,1,'{}','pre_update',605,0,?,?);
		INSERT INTO executor_snapshot_claims(snapshot_id,executor_id,executor_run_id,claimed_at) VALUES(703,1,604,?);

		INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at)
		VALUES(801,501,1,'t1','fp1','ik1','eh1','{}','pending','manual',?,?);
		INSERT INTO deployment_admission_events(id,plan_id,event,payload,created_at,attempts,due_at)
		VALUES(901,801,'executor_approval_required','{}',?,0,?);

		INSERT INTO release_notification_outbox(notifier_id,event,dedupe_key,release,status,attempts,available_at,created_at)
		VALUES(1,'new_release','app|sha256:ccc','{}','pending',0,?,?);
		INSERT INTO executor_notification_outbox(run_id,notifier_id,event,final_result,payload,status,attempts,available_at,created_at)
		VALUES(603,1,'executor_run_success','success','{}','pending',0,?,?);
		INSERT INTO deployment_admission_notification_outbox(admission_event_id,notifier_id,event,payload,status,attempts,available_at,created_at)
		VALUES(901,1,'executor_approval_required','{}','pending',0,?,?);
	`,
		oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO, oldISO,
		"2026-01-01T00:00:00", "2026-01-01T00:00:00",
		"2026-01-02T00:00:00", "2026-01-02T00:00:00",
		"2026-01-03T00:00:00", "2026-01-03T00:00:00",
		"2026-01-04T00:00:00", "2026-01-04T00:00:00",
		recentISO,
		nowTS, nowTS+3600, nowTS, nowTS, nowTS, nowTS, nowTS, nowTS, nowTS, nowTS,
	)

	// --- Test A: PruneFetchRuns ---
	prunedRuns, err := q.PruneFetchRuns(ctx, 90, 500, now)
	if err != nil || prunedRuns != 1 {
		t.Fatalf("PruneFetchRuns: pruned=%d err=%v want 1", prunedRuns, err)
	}
	eqQuery(t, q, "101,102,103,104,105", "SELECT group_concat(id) FROM (SELECT id FROM source_fetch_runs ORDER BY id)")
	eqQuery(t, q, "1", "SELECT COUNT(*) FROM task_triggers WHERE trigger_key='tk-keep'")

	// --- Test B: CleanupReleaseHistory (retention=1, task protection + merged chain + latest-run observation + FK=ON alias cascade) ---
	ret1 := 1
	relRes, err := q.CleanupReleaseHistory(ctx, &ret1, true)
	if err != nil {
		t.Fatalf("CleanupReleaseHistory failed: %v", err)
	}
	if relRes.TrackersScanned != 1 || relRes.TrackerReleaseHistoryDeleted != 3 || relRes.SourceReleaseHistoryDeleted != 1 || !relRes.SQLiteOptimizePerformed || !relRes.WALCheckpointPerformed {
		t.Fatalf("unexpected CleanupReleaseHistory result: %+v", relRes)
	}
	eqQuery(t, q, "401,403,404", "SELECT group_concat(id) FROM (SELECT id FROM tracker_release_history ORDER BY id)")
	eqQuery(t, q, "sha256:bbb,sha256:ddd", "SELECT group_concat(identity_key) FROM (SELECT identity_key FROM tracker_release_history_tombstones ORDER BY identity_key)")
	eqQuery(t, q, "201,203,204,205", "SELECT group_concat(id) FROM (SELECT id FROM source_release_history ORDER BY id)")
	eqQuery(t, q, "301,303", "SELECT group_concat(id) FROM (SELECT id FROM source_release_aliases ORDER BY id)")

	// --- Test C: PruneOldExecutorRuns ---
	prunedExecRuns, err := q.PruneOldExecutorRuns(ctx, 90, now)
	if err != nil || prunedExecRuns != 1 {
		t.Fatalf("PruneOldExecutorRuns: pruned=%d err=%v want 1", prunedExecRuns, err)
	}
	eqQuery(t, q, "602,603,604,605", "SELECT group_concat(id) FROM (SELECT id FROM executor_run_history ORDER BY id)")

	// --- Test D: In-use & locked snapshots protection (single delete + batch retention cleanup) ---
	if err := q.DeleteExecutorSnapshot(ctx, adminTok, 1, 702); !errors.Is(err, ErrSnapshotLocked) {
		t.Fatalf("locked snapshot delete expected ErrSnapshotLocked, got %v", err)
	}
	if err := q.DeleteExecutorSnapshot(ctx, adminTok, 1, 703); !errors.Is(err, ErrSnapshotInUse) {
		t.Fatalf("claimed snapshot delete expected ErrSnapshotInUse, got %v", err)
	}
	execQueue(t, q, "INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.executor_snapshot_retention_count','1',?)", recentISO)
	snapRes, err := q.CleanupSnapshotHistory(ctx)
	if err != nil {
		t.Fatalf("CleanupSnapshotHistory failed: %v", err)
	}
	if snapRes.ExecutorsScanned != 1 || snapRes.ExecutorsPruned != 1 || snapRes.SnapshotsDeleted != 1 {
		t.Fatalf("unexpected CleanupSnapshotHistory: %+v", snapRes)
	}
	eqQuery(t, q, "702,703,704", "SELECT group_concat(id) FROM (SELECT id FROM executor_snapshots ORDER BY id)")

	execQueue(t, q, "DELETE FROM executor_snapshot_claims WHERE snapshot_id=703")
	execQueue(t, q, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,due_at,created_at,updated_at)
		VALUES('recover','recover:1','protect','fixture','queued','{"executor_id":1,"snapshot_id":703}','{}',0,0,1,1,1)`)
	for _, state := range []string{"queued", "retry_wait", "needs_attention"} {
		execQueue(t, q, `UPDATE tasks SET state=? WHERE dedupe_key='protect'`, state)
		if err := q.DeleteExecutorSnapshot(ctx, adminTok, 1, 703); !errors.Is(err, ErrSnapshotInUse) {
			t.Fatal(state, err)
		}
		if deleted, err := q.PruneExecutorSnapshots(ctx, 1, 1); err != nil || len(deleted) != 0 {
			t.Fatal(state, deleted, err)
		}
	}
	execQueue(t, q, `UPDATE tasks SET state='failed' WHERE dedupe_key='protect'`)
	if err := q.DeleteExecutorSnapshot(ctx, adminTok, 1, 703); err != nil {
		t.Fatalf("DeleteExecutorSnapshot after claim release failed: %v", err)
	}
	if err := q.DeleteExecutorSnapshot(ctx, adminTok, 1, 703); !errors.Is(err, taskmgmt.ErrSnapshotMissing) {
		t.Fatalf("second delete expected ErrSnapshotMissing, got %v", err)
	}

	// --- Test E: Source removal with legal parents (bound source rejected; unbound source removed cleanly under FK=ON) ---
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		_, e := (trackerCommands{tx: tx, now: now}).removals(ctx, 1, []int64{11}, false)
		return e
	})
	if err == nil {
		t.Fatalf("removing bound source 10 should be rejected")
	}
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		cmd := trackerCommands{tx: tx, now: now}
		ids, e := cmd.removals(ctx, 1, []int64{10}, false)
		if e != nil {
			return e
		}
		return cmd.removeSources(ctx, 1, ids)
	})
	if err != nil {
		t.Fatalf("removing unbound source 11 under FK=ON failed: %v", err)
	}
	eqQuery(t, q, "10", "SELECT group_concat(id) FROM aggregate_tracker_sources")
	eqQuery(t, q, "201,203,205", "SELECT group_concat(id) FROM (SELECT id FROM source_release_history ORDER BY id)")

	// --- Test F: Notification deduplication invariants across all 3 outbox tables ---
	execQueue(t, q, `
		INSERT OR IGNORE INTO release_notification_outbox(notifier_id,event,dedupe_key,release,status,attempts,available_at,created_at)
		VALUES(1,'new_release','app|sha256:ccc','{}','pending',0,?,?);
		INSERT OR IGNORE INTO executor_notification_outbox(run_id,notifier_id,event,final_result,payload,status,attempts,available_at,created_at)
		VALUES(603,1,'executor_run_success','success','{}','pending',0,?,?);
		INSERT OR IGNORE INTO deployment_admission_notification_outbox(admission_event_id,notifier_id,event,payload,status,attempts,available_at,created_at)
		VALUES(901,1,'executor_approval_required','{}','pending',0,?,?);
	`, nowTS, nowTS, nowTS, nowTS, nowTS, nowTS)
	eqQuery(t, q, "1", "SELECT COUNT(*) FROM release_notification_outbox WHERE dedupe_key='app|sha256:ccc'")
	eqQuery(t, q, "1", "SELECT COUNT(*) FROM executor_notification_outbox WHERE run_id=603")
	eqQuery(t, q, "1", "SELECT COUNT(*) FROM deployment_admission_notification_outbox WHERE admission_event_id=901")

	// --- Test G: Final FK + relation audit must be 100% clean ---
	violations, err := AuditDatabase(ctx, filepath.Join(dir, "releases.db"))
	if err != nil || len(violations) != 0 {
		t.Fatalf("AuditDatabase failed after all cleanups: violations=%+v err=%v", violations, err)
	}
}

func TestRetentionCleanupAndSnapshotDeleteHTTP(t *testing.T) {
	q, _ := newTestQueue(t)
	adminTok := fixtureApprover(t, q)
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	controller.RegisterSettings(r, q, access)
	controller.RegisterSnapshotLocks(r, q)

	nowISO := "2026-10-20T12:00:00"
	execQueue(t, q, `
		INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'c','docker','{}',?,?);
		INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at)
		VALUES(1,'ex','docker',1,'app',1,'immediate','{}',?,?);
		INSERT INTO executor_run_history(id,executor_id,from_version,to_version,status,started_at,created_at) VALUES(10,1,'1','2','failed',?,?);
		INSERT INTO executor_snapshots(id,executor_id,snapshot_data,trigger,executor_run_id,locked,created_at,updated_at) VALUES
		(1,1,'{}','pre_update',NULL,0,'2026-01-01T00:00:00','2026-01-01T00:00:00'),
		(2,1,'{}','pre_update',NULL,1,'2026-01-02T00:00:00','2026-01-02T00:00:00'),
		(3,1,'{}','pre_update',10,0,'2026-01-03T00:00:00','2026-01-03T00:00:00'),
		(4,1,'{}','pre_update',NULL,0,'2026-01-04T00:00:00','2026-01-04T00:00:00');
		INSERT INTO executor_snapshot_claims(snapshot_id,executor_id,executor_run_id,claimed_at) VALUES(3,1,10,?);
		INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.executor_snapshot_retention_count','1',?);
	`, nowISO, nowISO, nowISO, nowISO, nowISO, nowISO, nowISO, nowISO)

	call := func(method, path, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	if w := call(http.MethodPost, "/api/settings/actions/cleanup-release-history", ""); w.Code != 401 {
		t.Fatalf("unauth cleanup-release-history=%d want 401", w.Code)
	}
	if w := call(http.MethodPost, "/api/settings/actions/cleanup-snapshot-history", ""); w.Code != 401 {
		t.Fatalf("unauth cleanup-snapshot-history=%d want 401", w.Code)
	}
	if w := call(http.MethodDelete, "/api/executors/1/snapshots/1", ""); w.Code != 401 {
		t.Fatalf("unauth delete snapshot=%d want 401", w.Code)
	}

	w := call(http.MethodPost, "/api/settings/actions/cleanup-release-history", adminTok)
	if w.Code != 200 {
		t.Fatalf("cleanup-release-history=%d body=%s", w.Code, w.Body.String())
	}
	var relBody map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &relBody); err != nil || relBody["action"] != "release_history_cleanup" {
		t.Fatalf("unexpected cleanup-release-history body: %s", w.Body.String())
	}

	w = call(http.MethodPost, "/api/settings/actions/cleanup-snapshot-history", adminTok)
	if w.Code != 200 {
		t.Fatalf("cleanup-snapshot-history=%d body=%s", w.Code, w.Body.String())
	}
	var snapBody map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &snapBody); err != nil || snapBody["action"] != "snapshot_history_cleanup" || int(snapBody["snapshots_deleted"].(float64)) != 1 {
		t.Fatalf("unexpected cleanup-snapshot-history body: %s", w.Body.String())
	}

	if w := call(http.MethodDelete, "/api/executors/1/snapshots/2", adminTok); w.Code != 409 || !strings.Contains(w.Body.String(), "locked") {
		t.Fatalf("locked delete=%d body=%s", w.Code, w.Body.String())
	}
	if w := call(http.MethodDelete, "/api/executors/1/snapshots/3", adminTok); w.Code != 409 || !strings.Contains(w.Body.String(), "currently in use") {
		t.Fatalf("claimed delete=%d body=%s", w.Code, w.Body.String())
	}
	if w := call(http.MethodDelete, "/api/executors/1/snapshots/999", adminTok); w.Code != 404 {
		t.Fatalf("missing snapshot delete=%d body=%s", w.Code, w.Body.String())
	}
	if w := call(http.MethodDelete, "/api/executors/999/snapshots/4", adminTok); w.Code != 404 {
		t.Fatalf("missing executor delete=%d body=%s", w.Code, w.Body.String())
	}

	execQueue(t, q, "DELETE FROM executor_snapshot_claims WHERE snapshot_id=3")
	w = call(http.MethodDelete, "/api/executors/1/snapshots/3", adminTok)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"message":"Snapshot deleted"`) || !strings.Contains(w.Body.String(), `"deleted":1`) {
		t.Fatalf("delete released snapshot=%d body=%s", w.Code, w.Body.String())
	}
}

func explainPlan(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN failed: %v", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, detail)
	}
	return strings.Join(lines, " | ")
}

var vmStepRe = regexp.MustCompile("Virtual Machine Steps:\\s+(\\d+)")

func measureVMStepsCLI(t *testing.T, dbPath, sqlStmt string) (int, bool) {
	t.Helper()
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		return 0, false
	}
	script := ".stats on\n" + sqlStmt + ";\n"
	cmd := exec.Command(bin, dbPath)
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sqlite3 .stats failed: %v\n%s", err, string(out))
	}
	m := vmStepRe.FindStringSubmatch(string(out))
	if len(m) != 2 {
		return 0, false
	}
	steps, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return steps, true
}

func measureQuery(t *testing.T, db *sql.DB, iters int, query string, args ...any) time.Duration {
	t.Helper()
	for i := 0; i < 5; i++ {
		rows, err := db.Query(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
		}
		rows.Close()
	}
	start := time.Now()
	// Bound diagnostic timing under -race; the assertions use plans and VM steps.
	samples := 0
	for samples < iters && (samples < 5 || time.Since(start) < time.Second) {
		samples++
		rows, err := db.Query(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
		}
		rows.Close()
	}
	return time.Since(start) / time.Duration(samples)
}

func parseDbmateSections(t *testing.T, path string) (string, string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migration %s: %v", path, err)
	}
	text := string(raw)
	upIdx := strings.Index(text, "-- migrate:up")
	downIdx := strings.Index(text, "-- migrate:down")
	if upIdx < 0 || downIdx < 0 || downIdx <= upIdx {
		t.Fatalf("invalid dbmate migration sections in %s", path)
	}
	return strings.TrimSpace(text[upIdx+len("-- migrate:up") : downIdx]), strings.TrimSpace(text[downIdx+len("-- migrate:down"):])
}

func TestCandidateIndexReadWriteReport(t *testing.T) {
	ctx := t.Context()
	q, dir := newTestQueue(t)
	defer q.Close()
	dbPath := filepath.Join(dir, "releases.db")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=rw&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	migPath := filepath.Join("..", "..", "dbmate", "migrations", "20261020000001_task_and_admission_indexes.sql")
	upSQL, downSQL := parseDbmateSections(t, migPath)

	if _, err := db.Exec(downSQL); err != nil {
		t.Fatalf("migrate:down baseline prep failed: %v", err)
	}

	nowISO := "2026-10-20T12:00:00"
	nowTS := float64(time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC).Unix())

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'c','docker','{}',?,?)", nowISO, nowISO); err != nil {
		t.Fatal(err)
	}
	for e := 1; e <= 40; e++ {
		if _, err := tx.Exec("INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(?,?,'docker',1,'app',1,'immediate','{}',?,?)", e, fmt.Sprintf("ex-%d", e), nowISO, nowISO); err != nil {
			t.Fatal(err)
		}
	}
	taskStmt, err := tx.Prepare("INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,0,1,0,0,?,?)")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 12000; i++ {
		kind := "fetch"
		payload := fmt.Sprintf(`{"tracker_id":%d}`, (i%50)+1)
		result := `{"fetched":5}`
		state := "succeeded"
		if i > 8000 && i <= 11500 {
			kind = "deploy"
			exID := (i % 40) + 1
			payload = fmt.Sprintf(`{"executor_id":%d,"config_identity":"cid-%d"}`, exID, exID)
			if i%5 == 0 {
				result = `{"mutation_started":1,"baseline_status":"clean"}`
			} else {
				result = `{"mutation_started":0}`
			}
			if i > 11460 {
				state = "needs_attention"
			}
		} else if i > 11500 {
			kind = "recover"
			exID := (i % 40) + 1
			payload = fmt.Sprintf(`{"executor_id":%d,"config_identity":"cid-%d"}`, exID, exID)
		}
		if _, err := taskStmt.Exec(i, kind, fmt.Sprintf("rk-%d", i), fmt.Sprintf("dk-%d", i), "lbl", state, payload, result, nowTS, nowTS); err != nil {
			t.Fatal(err)
		}
	}
	taskStmt.Close()

	planStmt, err := tx.Prepare("INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(?,?,?,'t','fp','ik','eh','{}','applied','auto',?,?)")
	if err != nil {
		t.Fatal(err)
	}
	evStmt, err := tx.Prepare("INSERT INTO deployment_admission_events(id,plan_id,event,payload,created_at,expanded_at,attempts,due_at) VALUES(?,?,?,?,?,?,0,?)")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 12000; i++ {
		taskID := 8001 + (i % 3400)
		exID := (i % 40) + 1
		if _, err := planStmt.Exec(i, taskID, exID, nowTS, nowTS+3600); err != nil {
			t.Fatal(err)
		}
		var expanded any = nowTS
		if i > 11990 {
			expanded = nil
		}
		if _, err := evStmt.Exec(i, i, "executor_approval_required", "{}", nowTS, expanded, nowTS-10); err != nil {
			t.Fatal(err)
		}
	}
	planStmt.Close()
	evStmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	_, _ = db.Exec("ANALYZE")
	_, _ = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")

	qDeployLatest := "SELECT id,state FROM tasks WHERE kind='deploy' AND json_extract(payload,'$.executor_id')=? AND json_extract(result,'$.mutation_started')=1 ORDER BY id DESC LIMIT 1"
	qDeployAttention := "SELECT id FROM tasks WHERE id<? AND kind IN ('deploy','recover') AND state='needs_attention' AND json_extract(payload,'$.executor_id')=?"
	qAdmissionPoll := "SELECT id,plan_id,event,payload,attempts FROM deployment_admission_events WHERE expanded_at IS NULL AND due_at<=? ORDER BY id LIMIT 1"

	sqlDeployLatest := "SELECT id,state FROM tasks WHERE kind='deploy' AND json_extract(payload,'$.executor_id')=17 AND json_extract(result,'$.mutation_started')=1 ORDER BY id DESC LIMIT 1"
	sqlDeployAttention := "SELECT id FROM tasks WHERE id<12000 AND kind IN ('deploy','recover') AND state='needs_attention' AND json_extract(payload,'$.executor_id')=17"
	sqlAdmissionPoll := fmt.Sprintf("SELECT id,plan_id,event,payload,attempts FROM deployment_admission_events WHERE expanded_at IS NULL AND due_at<=%.0f ORDER BY id LIMIT 1", nowTS)

	basePlan1a := explainPlan(t, db, qDeployLatest, 17)
	basePlan1b := explainPlan(t, db, qDeployAttention, 12000, 17)
	basePlan2 := explainPlan(t, db, qAdmissionPoll, nowTS)

	baseVM1a, hasVM := measureVMStepsCLI(t, dbPath, sqlDeployLatest)
	baseVM1b, _ := measureVMStepsCLI(t, dbPath, sqlDeployAttention)
	baseVM2, _ := measureVMStepsCLI(t, dbPath, sqlAdmissionPoll)

	baseDur1a := measureQuery(t, db, 100, qDeployLatest, 17)
	baseDur1b := measureQuery(t, db, 100, qDeployAttention, 12000, 17)
	baseDur2 := measureQuery(t, db, 100, qAdmissionPoll, nowTS)

	measureWrites := func(offset int) (time.Duration, time.Duration) {
		startT := time.Now()
		wtx, _ := db.BeginTx(ctx, nil)
		ts, _ := wtx.Prepare("INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,0,1,0,0,?,?)")
		for i := 0; i < 500; i++ {
			id := offset + i
			_, _ = ts.Exec(id, "deploy", fmt.Sprintf("wrk-%d", id), fmt.Sprintf("wdk-%d", id), "lbl", "succeeded", fmt.Sprintf(`{"executor_id":%d}`, (i%40)+1), `{"mutation_started":1}`, nowTS, nowTS)
		}
		ts.Close()
		_ = wtx.Commit()
		dTasks := time.Since(startT)

		startE := time.Now()
		etx, _ := db.BeginTx(ctx, nil)
		ps, _ := etx.Prepare("INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(?,?,?,'t','fp','ik','eh','{}','applied','auto',?,?)")
		es, _ := etx.Prepare("INSERT INTO deployment_admission_events(id,plan_id,event,payload,created_at,expanded_at,attempts,due_at) VALUES(?,?,?,?,?,?,0,?)")
		for i := 0; i < 500; i++ {
			id := offset + i
			_, _ = ps.Exec(id, 8001, (i%40)+1, nowTS, nowTS+3600)
			_, _ = es.Exec(id, id, "executor_approval_required", "{}", nowTS, nil, nowTS)
		}
		ps.Close()
		es.Close()
		_ = etx.Commit()
		dEvents := time.Since(startE)
		return dTasks, dEvents
	}

	baseWriteTasks, baseWriteEvents := measureWrites(50000)

	if _, err := db.Exec(upSQL); err != nil {
		t.Fatalf("apply migration up failed: %v", err)
	}
	if _, err := db.Exec(upSQL); err != nil {
		t.Fatalf("re-apply migration up (idempotency) failed: %v", err)
	}
	_, _ = db.Exec("ANALYZE")
	_, _ = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")

	idxPlan1a := explainPlan(t, db, qDeployLatest, 17)
	idxPlan1b := explainPlan(t, db, qDeployAttention, 12000, 17)
	idxPlan2 := explainPlan(t, db, qAdmissionPoll, nowTS)

	idxVM1a, _ := measureVMStepsCLI(t, dbPath, sqlDeployLatest)
	idxVM1b, _ := measureVMStepsCLI(t, dbPath, sqlDeployAttention)
	idxVM2, _ := measureVMStepsCLI(t, dbPath, sqlAdmissionPoll)

	idxDur1a := measureQuery(t, db, 100, qDeployLatest, 17)
	idxDur1b := measureQuery(t, db, 100, qDeployAttention, 12000, 17)
	idxDur2 := measureQuery(t, db, 100, qAdmissionPoll, nowTS)

	idxWriteTasks, idxWriteEvents := measureWrites(60000)

	t.Logf("CANDIDATE_INDEX_REPORT (migration=20261020000001_task_and_admission_indexes.sql, vm_stats=%v):", hasVM)
	t.Logf("  [Index 1a: deploy latest mutation] BEFORE: plan=%q vm=%d avg=%v | AFTER: plan=%q vm=%d avg=%v (speedup=%.1fx, vm_reduction=%.1fx)",
		basePlan1a, baseVM1a, baseDur1a, idxPlan1a, idxVM1a, idxDur1a, float64(baseDur1a)/float64(max(idxDur1a, 1)), float64(baseVM1a)/float64(max(idxVM1a, 1)))
	t.Logf("  [Index 1b: deploy/recover needs_attention] BEFORE: plan=%q vm=%d avg=%v | AFTER: plan=%q vm=%d avg=%v (speedup=%.1fx, vm_reduction=%.1fx)",
		basePlan1b, baseVM1b, baseDur1b, idxPlan1b, idxVM1b, idxDur1b, float64(baseDur1b)/float64(max(idxDur1b, 1)), float64(baseVM1b)/float64(max(idxVM1b, 1)))
	t.Logf("  [Index 2: admission unexpanded poll] BEFORE: plan=%q vm=%d avg=%v | AFTER: plan=%q vm=%d avg=%v (speedup=%.1fx, vm_reduction=%.1fx)",
		basePlan2, baseVM2, baseDur2, idxPlan2, idxVM2, idxDur2, float64(baseDur2)/float64(max(idxDur2, 1)), float64(baseVM2)/float64(max(idxVM2, 1)))
	t.Logf("  [Write cost 500 tasks] BEFORE=%v AFTER=%v", baseWriteTasks, idxWriteTasks)
	t.Logf("  [Write cost 500 admission events] BEFORE=%v AFTER=%v", baseWriteEvents, idxWriteEvents)

	if !strings.Contains(idxPlan1a, "idx_tasks_kind_executor_id") {
		t.Fatalf("expected idx_tasks_kind_executor_id to be used for qDeployLatest, got: %s", idxPlan1a)
	}
	if !strings.Contains(idxPlan1b, "idx_tasks_kind_executor_id") {
		t.Fatalf("expected idx_tasks_kind_executor_id to be used for qDeployAttention, got: %s", idxPlan1b)
	}
	if !strings.Contains(idxPlan2, "idx_deployment_admission_events_unexpanded") {
		t.Fatalf("expected idx_deployment_admission_events_unexpanded to be used for qAdmissionPoll, got: %s", idxPlan2)
	}
	if hasVM && (idxVM1a >= baseVM1a/10 || idxVM1b >= baseVM1b/10 || idxVM2 >= baseVM2/10) {
		t.Fatalf("expected >=10x VM step reduction, got 1a:%d->%d 1b:%d->%d 2:%d->%d", baseVM1a, idxVM1a, baseVM1b, idxVM1b, baseVM2, idxVM2)
	}

	if _, err := db.Exec(downSQL); err != nil {
		t.Fatalf("apply migration down failed: %v", err)
	}
	var idxCnt int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_tasks_kind_executor_id','idx_deployment_admission_events_unexpanded')").Scan(&idxCnt); err != nil || idxCnt != 0 {
		t.Fatalf("expected 0 indexes after migrate:down, got %d err=%v", idxCnt, err)
	}
}
