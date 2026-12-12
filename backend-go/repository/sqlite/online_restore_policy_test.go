package sqlite

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/backup"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

func TestDisabledOnlineRestoreRecoversInterruptedSwitchAndAllowsReview(t *testing.T) {
	ctx := t.Context()
	q, dir := newTestQueue(t)
	token := fixtureApprover(t, q)
	execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES
		('system.online_restore','false','now'), ('restore.review_required','false','now')`)
	files := NewRestoreFiles(q.dbPath)
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	if err := files.SaveOriginal(ctx); err != nil {
		t.Fatal(err)
	}
	if err := files.Persist(&backup.RestoreReceipt{State: "running", Phase: "switching", OriginalSaved: true}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.DB, []byte("interrupted switch"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(files.Keys); err != nil {
		t.Fatal(err)
	}
	h := &testRuntimeHarness{dir: dir}
	h.paused.Store(true)
	r := NewOnlineRestore(files.DB, h, nil)
	if err := r.Open(ctx); err != nil {
		t.Fatal(err)
	}
	defer r.Close(ctx)
	if rec, err := files.LoadReceipt(); err != nil || rec == nil || !rec.RolledBack || rec.State != "failed" || r.Enabled() {
		t.Fatalf("expected recovered original with online restore disabled: %+v %v", rec, err)
	}
	if err := files.Acquire(); err != nil {
		t.Fatalf("disabled restore retained the exclusive lock: %v", err)
	}
	files.Release()
	q = h.CurrentQueue()
	access := identity.Access{Reader: q.SessionReader(), KeyFunc: q.JWTKey}
	router := gin.New()
	controller.RegisterSettings(router, q, access)
	controller.RegisterBackups(router, func() controller.BackupService { return h.CurrentBackup() }, r, access)
	request := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, want, res.Body.String())
		}
		return res.Body.String()
	}
	assertList := func(pending bool) {
		t.Helper()
		body := request("GET", "/api/backups", "", 200)
		var list map[string]any
		if err := json.Unmarshal([]byte(body), &list); err != nil || list["online_restore_available"] != false || list["restore_review_required"] != pending || h.paused.Load() != pending {
			t.Fatalf("unexpected review state: %s, paused=%v", body, h.paused.Load())
		}
	}
	assertList(true)
	request("POST", "/api/backups/test.zip/restore-plan", "", 503)
	request("DELETE", "/api/backups/test.zip/restore-plan", "", 503)
	request("POST", "/api/backups/test.zip/restore", `{"confirm_name":"test.zip","data_loss_confirmed":true}`, 503)
	if _, err := r.Preview(ctx, "test.zip", 77); err == nil || err.Error() != "online_restore_unavailable" {
		t.Fatalf("direct preview bypassed policy: %v", err)
	}
	if _, err := r.Begin(ctx, "test.zip", backup.RestoreConfirmation{}, 77); err == nil || err.Error() != "online_restore_unavailable" {
		t.Fatalf("direct restore bypassed policy: %v", err)
	}
	request("POST", "/api/settings", `{"key":"restore.review_required","value":""}`, 403)
	request("DELETE", "/api/settings/restore.review_required", "", 403)
	request("POST", "/api/backups/restore-review", `{"reviewed":false}`, 400)
	assertList(true)
	execQueue(t, q, `CREATE TRIGGER deny_review BEFORE DELETE ON settings WHEN OLD.key='restore.review_required'
		BEGIN SELECT RAISE(ABORT, 'simulated review failure'); END`)
	request("POST", "/api/backups/restore-review", `{"reviewed":true}`, 500)
	assertList(true)
	execQueue(t, q, `DROP TRIGGER deny_review`)
	request("POST", "/api/backups/restore-review", `{"reviewed":true}`, 200)
	assertList(false)
}
