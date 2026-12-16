package sqlite

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
)

func TestSnapshotLockHTTP(t *testing.T) {
	for _, label := range []string{"lock", "repeat", "unlock", "ssh-lock", "ssh-unlock", "ssh-missing", "missing", "wrong-owner", "missing-executor", "bad-id", "anonymous", "csrf", "revoked", "non-admin", "late-failure"} {
		t.Run(label, func(t *testing.T) {
			q, token, router := runExecutorFixture(t)
			execQueue(t, q, `INSERT INTO executor_snapshots(id,executor_id,locked,snapshot_data,created_at,updated_at) VALUES(11,1,0,'{"private":"fixture-secret"}','old','old'); INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,update_mode,created_at,updated_at) VALUES(2,'other','docker',1,'edge','manual','old','old')`)
			controller.RegisterSnapshotLocks(router, q)
			path, want, state := "/api/executors/1/snapshots/11/lock", 200, "1"
			switch label {
			case "unlock":
				execQueue(t, q, `UPDATE executor_snapshots SET locked=1`)
				path, state = "/api/executors/1/snapshots/11/unlock", "0"
			case "ssh-lock", "ssh-unlock", "ssh-missing":
				execQueue(t, q, `UPDATE executors SET deployment_environment_type='ssh' WHERE id=1`)
				if label != "ssh-lock" {
					path, want, state = "/api/executors/1/snapshots/11/unlock", 409, "0"
					if label == "ssh-missing" {
						path = "/api/executors/1/snapshots/99/unlock"
					}
				}
			case "missing":
				path, want = "/api/executors/1/snapshots/99/lock", 404
			case "wrong-owner":
				path, want = "/api/executors/2/snapshots/11/lock", 404
			case "missing-executor":
				path, want = "/api/executors/99/snapshots/11/lock", 404
			case "bad-id":
				path, want = "/api/executors/no/snapshots/bad/lock", 422
			case "anonymous", "revoked":
				want = 401
				if label == "revoked" {
					execQueue(t, q, `DELETE FROM sessions`)
				}
			case "csrf":
				want = 403
			case "non-admin":
				execQueue(t, q, `UPDATE settings SET value='0' WHERE key='system.admin_user_id'`)
				want = 403
			case "late-failure":
				execQueue(t, q, `CREATE TRIGGER reject_lock AFTER UPDATE ON executor_snapshots BEGIN SELECT RAISE(ABORT,'fixture-secret'); END`)
				want = 500
			}
			if want != 200 {
				state = "0"
			}
			count := 1
			if label == "repeat" {
				count = 2
			}
			for range count {
				req := httptest.NewRequest("POST", path, nil)
				if label == "csrf" {
					req.Header.Set("Cookie", "releasetracker-access="+token)
				} else if label != "anonymous" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				res := httptest.NewRecorder()
				router.ServeHTTP(res, req)
				if res.Code != want || strings.Contains(res.Body.String(), "fixture-secret") {
					t.Fatal(res.Code, res.Body.String())
				}
			}
			eqQuery(t, q, state, `SELECT locked FROM executor_snapshots WHERE id=11`)
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
			eqQuery(t, q, "fixture-secret", `SELECT json_extract(snapshot_data,'$.private') FROM executor_snapshots WHERE id=11`)
			eqQuery(t, q, fmt.Sprint(want == 200), `SELECT CASE WHEN updated_at='old' THEN 'false' ELSE 'true' END FROM executor_snapshots WHERE id=11`)
		})
	}
}
