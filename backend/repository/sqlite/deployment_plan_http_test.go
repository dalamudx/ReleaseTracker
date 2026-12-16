package sqlite

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/gin-gonic/gin"
)

func TestDeploymentPlanHTTP(t *testing.T) {
	t.Parallel()
	for _, label := range []string{"stored", "refresh", "expired", "changed", "unavailable", "missing-reader", "missing-plan", "deleted", "deleted-during-read", "revoked", "revoked-during-read", "non-admin", "cancelled-during-read", "payload-changed", "config-changed", "binding-changed", "credential-changed", "late-write-failure", "approved", "unauthenticated", "cookie", "bad-id", "bad-refresh", "repeated-refresh"} {
		t.Run(label, func(t *testing.T) {
			q, c, ev := stageFixture(t)
			execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(1,'fixture',1,'now','now'); INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(1,1,'image','container','now','now'); UPDATE executors SET tracker_source_id=1,channel_name='stable',target_ref='{"mode":"container","container_name":"fixture"}' WHERE id=1`)
			p, e := q.StageDeployment(t.Context(), c, ev)
			if e != nil {
				t.Fatal(e)
			}
			token := fixtureApprover(t, q)
			q.now = func() time.Time { return time.Unix(103, 0) }
			url := "/api/tasks/100/deployment-plan?refresh=true"
			code, reads := 200, 1
			switch label {
			case "stored", "cookie":
				url = "/api/tasks/100/deployment-plan"
				reads = 0
			case "expired":
				url = "/api/tasks/100/deployment-plan"
				execQueue(t, q, `UPDATE deployment_plans SET expires_at=100`)
			case "unavailable", "missing-reader", "cancelled-during-read", "payload-changed", "config-changed", "binding-changed", "credential-changed", "late-write-failure":
				code = 409
			case "missing-plan":
				url = "/api/tasks/404/deployment-plan"
				code = 404
				reads = 0
			case "deleted":
				execQueue(t, q, `DELETE FROM executors WHERE id=1`)
				code = 410
				reads = 0
			case "deleted-during-read":
				code = 410
			case "revoked":
				execQueue(t, q, `DELETE FROM sessions`)
				code = 401
				reads = 0
			case "revoked-during-read":
				code = 401
			case "non-admin":
				execQueue(t, q, `UPDATE settings SET value='1' WHERE key='system.admin_user_id'`)
				code = 403
				reads = 0
			case "approved":
				execQueue(t, q, `UPDATE tasks SET approval_pending=0; UPDATE deployment_plans SET state='approved'`)
				reads = 0
			case "unauthenticated":
				code = 401
				reads = 0
			case "bad-id":
				url = "/api/tasks/nope/deployment-plan"
				code = 422
				reads = 0
			case "bad-refresh":
				url = "/api/tasks/100/deployment-plan?refresh=nope"
				code = 422
				reads = 0
			case "repeated-refresh":
				url = "/api/tasks/100/deployment-plan?refresh=false&refresh=yes"
			}
			calls := 0
			read := func(ctx context.Context, executor, task int64) (deployplan.Evidence, error) {
				calls++
				if executor != 1 || task != 100 {
					t.Fatal(executor, task)
				}
				switch label {
				case "unavailable":
					return deployplan.Evidence{}, errors.New("private-runtime-token")
				case "changed":
					ev.Configuration = fields{"current_image": "nginx:0.9.0"}
				case "deleted-during-read":
					execQueue(t, q, `DELETE FROM executors WHERE id=1`)
				case "revoked-during-read":
					execQueue(t, q, `DELETE FROM sessions`)
				case "cancelled-during-read":
					execQueue(t, q, `UPDATE tasks SET state='cancelled',approval_pending=0`)
				case "payload-changed":
					execQueue(t, q, `UPDATE tasks SET payload=json_set(payload,'$.config_identity','changed')`)
				case "config-changed":
					execQueue(t, q, `UPDATE executors SET target_ref='{"mode":"container","container_name":"other"}'`)
				case "binding-changed":
					execQueue(t, q, `UPDATE executors SET channel_name='other'`)
				case "credential-changed":
					execQueue(t, q, `UPDATE deployment_environments SET config='{"socket":"unix:///changed.sock"}'`)
				case "late-write-failure":
					execQueue(t, q, `CREATE TRIGGER fail_plan_read BEFORE UPDATE ON deployment_plans BEGIN SELECT RAISE(ABORT,'private-runtime-token'); END`)
				}
				return ev, nil
			}
			if label == "missing-reader" {
				read = nil
				reads = 0
			}
			r := gin.New()
			controller.RegisterTaskCommands(r, q)
			controller.RegisterHelmTakeover(r, q, nil)
			controller.RegisterDeploymentPlans(r, q, read)
			req := httptest.NewRequest("GET", url, nil)
			if label == "cookie" {
				req.Header.Set("Cookie", "releasetracker-access="+token)
			} else if label != "unauthenticated" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			if res.Code != code || calls != reads || strings.Contains(res.Body.String(), "private-runtime-token") {
				t.Fatalf("got %d %s reads=%d want %d reads=%d", res.Code, res.Body.String(), calls, code, reads)
			}
			if code == 409 && (strings.Contains(res.Body.String(), "fingerprint") || !strings.Contains(res.Body.String(), "deployment_evidence_unavailable")) {
				t.Fatal(res.Body.String())
			}
			if code == 410 {
				eqQuery(t, q, "superseded:0", `SELECT state||':'||approval_pending FROM tasks WHERE id=100`)
				eqQuery(t, q, "superseded", `SELECT state FROM deployment_plans WHERE id=?`, p.ID)
			}
			if label == "changed" {
				eqQuery(t, q, "superseded", `SELECT state FROM deployment_plans WHERE id=?`, p.ID)
				eqQuery(t, q, "2", `SELECT count(*) FROM deployment_plans`)
			}
			if label == "refresh" || label == "repeated-refresh" {
				eqQuery(t, q, "1", `SELECT count(*) FROM deployment_plans`)
				eqQuery(t, q, "1", `SELECT count(*) FROM deployment_admission_events`)
			}
			if label == "late-write-failure" {
				eqQuery(t, q, "1902", `SELECT expires_at FROM deployment_plans WHERE id=?`, p.ID)
				eqQuery(t, q, "1", `SELECT count(*) FROM deployment_admission_events`)
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
			eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=100`)
			if code == 200 && !strings.Contains(res.Body.String(), fmt.Sprintf(`"task_id":%d`, c.ID)) {
				t.Fatal(res.Body.String())
			}
		})
	}
}
