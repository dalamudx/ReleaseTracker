package sqlite

import (
	"database/sql"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
	"github.com/gin-gonic/gin"
)

func runExecutorFixture(t *testing.T) (*Queue, string, *gin.Engine) {
	t.Helper()
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'edge','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_type,source_key,source_config,created_at,updated_at) VALUES(10,71,'container','image','{"registry":"registry.invalid","image":"nginx"}','now','now');INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'isolated','docker',1,'{"socket":"unix:///not-mounted/docker.sock"}','now','now');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'demo','docker',1,'edge',10,'stable',1,'manual','{"mode":"container","container_name":"nginx"}','now','now'); INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.readiness_timeout_seconds','123','now')`)
	digest := "sha256:" + strings.Repeat("a", 64)
	if e := q.transaction(t.Context(), func(tx *sql.Tx) error {
		c := selection.Candidate{Release: discovery.Release{Tag: "1.0", Name: "1.0", Version: "1.0", Commit: &digest}, Kind: "container", Digest: &digest}
		if e := saveCandidates(t.Context(), tx, 10, "container", []string{"1.0"}, []selection.Candidate{c}, "2026-01-01"); e != nil {
			return e
		}
		return refreshSourceSelections(t.Context(), tx, 10, "2026-01-01")
	}); e != nil {
		t.Fatal(e)
	}
	r := gin.New()
	controller.RegisterExecutorRuns(r, q)
	return q, token, r
}

func TestExecutorUpdateModes(t *testing.T) {
	q, _, _ := runExecutorFixture(t)
	source, channel := int64(10), "stable"
	in := executormgmt.ExecutorInput{
		Name: "modes", DeploymentEnvironmentType: "docker", DeploymentEnvironmentID: 1,
		TrackerSourceID: &source, ChannelName: &channel,
		TargetRef: map[string]any{"mode": "container", "container_name": "web"},
	}
	created, err := q.CreateExecutor(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	id := created["id"].(int64)
	for _, mode := range []string{"manual", "immediate", "maintenance_window"} {
		var saved, policy string
		if mode != "manual" {
			in.UpdateMode = mode
			if _, err := q.UpdateExecutor(t.Context(), id, in); err != nil {
				t.Fatal(err)
			}
		}
		if err := q.db.QueryRow(`SELECT update_mode,auto_update_policy FROM executors WHERE id=?`, id).Scan(&saved, &policy); err != nil || saved != mode || policy != "all" {
			t.Fatalf("mode %s: saved %q, policy %q, error %v", mode, saved, policy, err)
		}
	}
	in.UpdateMode = "auto"
	if _, err := q.UpdateExecutor(t.Context(), id, in); err == nil {
		t.Fatal("accepted an update mode the scheduler cannot dispatch")
	}
}

func TestManualExecutorHTTP(t *testing.T) {
	t.Parallel()
	for _, label := range []string{"enqueue", "repeat", "unbound", "git-only", "missing", "disabled", "revoked", "non-admin", "bad-id", "cookie-csrf", "unconfirmed", "late-failure"} {
		t.Run(label, func(t *testing.T) {
			q, token, router := runExecutorFixture(t)
			path, want, tasks := "/api/executors/1/run", 202, "1"
			switch label {
			case "unbound":
				execQueue(t, q, `UPDATE executors SET tracker_source_id=NULL,channel_name=NULL`)
			case "git-only":
				execQueue(t, q, `UPDATE executors SET tracker_source_id=NULL,channel_name=NULL; UPDATE aggregate_tracker_sources SET source_type='github'`)
				want = 400
			case "missing":
				path, want = "/api/executors/99/run", 404
			case "disabled":
				execQueue(t, q, `UPDATE executors SET enabled=0`)
				want = 400
			case "revoked":
				execQueue(t, q, `DELETE FROM sessions`)
				want = 401
			case "non-admin":
				execQueue(t, q, `UPDATE settings SET value='0' WHERE key='system.admin_user_id'`)
				want = 403
			case "bad-id":
				path, want = "/api/executors/no/run", 422
			case "cookie-csrf":
				want = 403
			case "unconfirmed":
				execQueue(t, q, `UPDATE source_current_candidates SET confirmed=0; UPDATE source_inventory_scans SET updated_at='changed'`)
				want = 400
			case "late-failure":
				execQueue(t, q, `CREATE TRIGGER fail_trigger BEFORE INSERT ON task_triggers BEGIN SELECT RAISE(ABORT,'private-fixture-token'); END`)
				want = 500
			}
			if want != 202 {
				tasks = "0"
			}
			count := 1
			if label == "repeat" {
				count = 2
			}
			for range count {
				req := httptest.NewRequest("POST", path, nil)
				if label == "cookie-csrf" {
					req.Header.Set("Cookie", "releasetracker-access="+token)
				} else {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				res := httptest.NewRecorder()
				router.ServeHTTP(res, req)
				if res.Code != want || strings.Contains(res.Body.String(), "private-fixture-token") {
					t.Fatal(res.Code, res.Body.String())
				}
			}
			eqQuery(t, q, tasks, `SELECT count(*) FROM tasks`)
			eqQuery(t, q, "0", `SELECT count(*) FROM task_attempts`)
			if tasks == "0" {
				eqQuery(t, q, "0", `SELECT count(*) FROM task_triggers`)
			} else {
				eqQuery(t, q, "0:0:1:123", `SELECT attempts||':'||max_retries||':'||json_extract(payload,'$.manual')||':'||json_extract(payload,'$.health_check.readiness_timeout_seconds') FROM tasks`)
			}
		})
	}
}

func TestConcurrentManualRunsJoin(t *testing.T) {
	q, token, _ := runExecutorFixture(t)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			r, e := q.RunExecutor(t.Context(), token, 1)
			if e != nil {
				errs <- e
			} else if r.ID != 1 || r.State != "queued" {
				errs <- fmt.Errorf("unexpected receipt: %v", r)
			}
		})
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "0", `SELECT count(*) FROM task_attempts`)
}
