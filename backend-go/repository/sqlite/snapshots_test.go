package sqlite

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
)

func TestSnapshotReadsHTTP(t *testing.T) {
	q, token, router := runExecutorFixture(t)
	execQueue(t, q, `INSERT INTO executor_snapshots(id,executor_id,snapshot_data,created_at,updated_at) VALUES(11,1,'{"api_token":"private-fixture","env":["DB_PASSWORD=private-fixture","PUBLIC=visible"],"number":9007199254740993}','2026-01-01','unchanged')`)
	controller.RegisterSnapshotReads(router, q)
	controller.RegisterSnapshotLocks(router, q)
	for _, c := range []struct {
		path, mode string
		code       int
	}{
		{"/api/executors/1/snapshots", "bearer", 200},
		{"/api/executors/1/snapshots?page=9223372036854775807&page_size=100", "bearer", 200},
		{"/api/executors/1/snapshots?page=0", "bearer", 422},
		{"/api/executors/1/snapshots?page_size=101", "bearer", 422},
		{"/api/executors/1/snapshots/11", "bearer", 200},
		{"/api/executors/1/snapshots/11", "cookie", 200},
		{"/api/executors/1/snapshots/11", "anonymous", 401},
		{"/api/executors/1/snapshots/99", "bearer", 404},
		{"/api/executors/99/snapshots/11", "bearer", 404},
		{"/api/executors/1/snapshots", "non-admin", 403},
		{"/api/executors/1/snapshots/11", "non-admin", 403},
		{"/api/executors/1/snapshots", "revoked", 401},
		{"/api/executors/1/snapshots/11", "revoked", 401},
	} {
		t.Run(fmt.Sprintf("%s/%s", c.path, c.mode), func(t *testing.T) {
			if c.mode == "non-admin" {
				execQueue(t, q, `UPDATE settings SET value='0' WHERE key='system.admin_user_id'`)
			}
			if c.mode == "revoked" {
				execQueue(t, q, `DELETE FROM sessions`)
			}
			req := httptest.NewRequest("GET", c.path, nil)
			if c.mode == "cookie" {
				req.Header.Set("Cookie", "releasetracker-access="+token)
			} else if c.mode != "anonymous" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			body := res.Body.String()
			if res.Code != c.code || strings.Contains(body, "private-fixture") {
				t.Fatal(res.Code, body)
			}
			if c.code == 200 && strings.HasSuffix(c.path, "/11") && (!strings.Contains(body, "***REDACTED***") || !strings.Contains(body, "9007199254740993")) {
				t.Fatal(body)
			}
			if c.code == 200 && strings.HasSuffix(c.path, "/snapshots") && strings.Contains(body, "snapshot_data") {
				t.Fatal(body)
			}
		})
	}
	eqQuery(t, q, "unchanged", `SELECT updated_at FROM executor_snapshots WHERE id=11`)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "0", `SELECT locked FROM executor_snapshots WHERE id=11`)
}
