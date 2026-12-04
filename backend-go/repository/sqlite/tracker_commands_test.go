package sqlite

import (
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/trackermgmt"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestReleasedTrackerCommands(t *testing.T) {
	root := os.Getenv("RT_MANAGEMENT_DB")
	if root == "" {
		t.Skip("requires tracker-management admin sessions")
	}
	dir := t.TempDir()
	for _, name := range []string{"releases.db", "system-secrets.json"} {
		raw, e := os.ReadFile(filepath.Join(root, name))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, name), raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	var oracle struct {
		Checks []struct {
			Name, Mode string
			Code       int
			Body       fields
		}
	}
	raw, e := os.ReadFile(filepath.Join(root, "admin.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &oracle); e != nil || len(oracle.Checks) != 7 {
		t.Fatal(e, len(oracle.Checks))
	}
	token, e := os.ReadFile(filepath.Join(root, "access"))
	if e != nil {
		t.Fatal(e)
	}
	r := gin.New()
	controller.RegisterTrackerWrites(r, uc.Admin{Store: q})
	for _, s := range oracle.Checks {
		if s.Mode == "running" {
			c, e := q.Claim(t.Context(), "fetch", time.Minute, 1)
			if e != nil || c == nil {
				t.Fatal(e, c)
			}
		}
		if s.Mode == "revoked" {
			execQueue(t, q, `DELETE FROM sessions`)
		}
		req := httptest.NewRequest("POST", "/api/trackers/"+url.PathEscape(s.Name)+"/check", nil)
		if s.Mode == "no-csrf" {
			req.Header.Set("Cookie", "releasetracker-access="+string(token))
		} else {
			req.Header.Set("Authorization", "Bearer "+string(token))
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var got fields
		if e = json.Unmarshal(w.Body.Bytes(), &got); e != nil || w.Code != s.Code || !reflect.DeepEqual(got, s.Body) {
			t.Fatalf("%s %s: %d %v want %d %v (%v)", s.Mode, s.Name, w.Code, got, s.Code, s.Body, e)
		}
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE kind='fetch'`)
	eqQuery(t, q, "3", `SELECT count(*) FROM task_triggers WHERE task_id IN (SELECT id FROM tasks WHERE kind='fetch')`)
	var orphan int
	if e = q.db.QueryRow(`SELECT 1 FROM pragma_foreign_key_check`).Scan(&orphan); e != sql.ErrNoRows {
		t.Fatal("FK check", e)
	}
}
