package sqlite

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/api/route"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
)

func TestReleasedExecutorHistory(t *testing.T) {
	releasedExecutorHTTP(t, "executor-history.json", 24)
}

func TestReleasedExecutorHistoryList(t *testing.T) {
	releasedExecutorHTTP(t, "executor-list.json", 17)
}

func TestReleasedExecutorHistoryDetail(t *testing.T) {
	releasedExecutorHTTP(t, "executor-detail.json", 24)
}

func TestReleasedExecutorHistoryConfiguration(t *testing.T) {
	releasedExecutorHTTP(t, "executor-config.json", 24)
}

func releasedExecutorHTTP(t *testing.T, filename string, count int) {
	dir := os.Getenv("RT_EXECUTOR_HISTORY_DB")
	if dir == "" {
		t.Skip("requires executor-history admin response oracle")
	}
	var cases []struct {
		URL  string
		Code int
		Body map[string]any
		Auth bool
	}
	raw, e := os.ReadFile(filepath.Join(dir, filename))
	if e != nil {
		t.Fatal(e)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if e = decoder.Decode(&cases); e != nil || len(cases) != count {
		t.Fatal(len(cases), e)
	}
	p, e := OpenPreview(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	token, e := os.ReadFile(filepath.Join(dir, "access"))
	if e != nil {
		t.Fatal(e)
	}
	r := route.New(controller.Health{}, identity.Access{Reader: p, Key: p.JWTVerificationKey()}, p, p, p, p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if filename == "executor-config.json" {
		q, err := OpenQueue(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()
		live := gin.New()
		controller.RegisterExecutorConfiguration(live, q, nil)
		r = live
	}
	for _, c := range cases {
		request := httptest.NewRequest("GET", c.URL, nil)
		if c.Auth {
			request.Header.Set("Authorization", "Bearer "+string(token))
		}
		result := httptest.NewRecorder()
		r.ServeHTTP(result, request)
		var got map[string]any
		decoder := json.NewDecoder(bytes.NewReader(result.Body.Bytes()))
		decoder.UseNumber()
		if e = decoder.Decode(&got); e != nil || result.Code != c.Code || !reflect.DeepEqual(got, c.Body) {
			t.Fatalf("%s status=%d want=%d body=%s want=%v err=%v", c.URL, result.Code, c.Code, result.Body.String(), c.Body, e)
		}
	}
	t.Logf("%d released %s HTTP responses match", len(cases), filename)
}

func TestExecutorHistoryPagination(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'fixture','docker',1,'{}','2026-01-01','2026-01-01');INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(1,'fixture','2026-01-01','2026-01-01');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture',1,'immediate','{}','2026-01-01','2026-01-01')`)
	for _, status := range []string{"success", "failed", "success"} {
		execQueue(t, q, `INSERT INTO executor_run_history(executor_id,started_at,status,to_version,message,diagnostics,created_at) VALUES(1,'2026-01-01T12:00:00',?,'v2.0','Needle','{}','2026-01-01T12:00:00')`, status)
	}
	p := &Preview{db: q.db}
	result, e := p.ExecutorHistory(t.Context(), 1, 1, 1, "success", "needle")
	if e != nil {
		t.Fatal(e)
	}
	items := result["items"].([]fields)
	if result["total"] != int64(2) || len(items) != 1 || items[0]["id"] != int64(1) {
		t.Fatal(result)
	}
	result, e = p.ExecutorHistory(t.Context(), 1, 0, 0, "", "")
	if e != nil || len(result["items"].([]fields)) != 0 || result["total"] != int64(3) {
		t.Fatal(result, e)
	}
	result, e = p.ExecutorHistory(t.Context(), 1, 0, 20, "' OR 1=1 --", "")
	if e != nil || result["total"] != int64(0) {
		t.Fatal(result, e)
	}
	if _, e = p.ExecutorHistory(t.Context(), 999, 0, 20, "", ""); e == nil {
		t.Fatal("missing executor accepted")
	}

	token := fixtureApprover(t, q)
	r := route.New(controller.Health{}, identity.Access{Reader: sessionQueries{q.db}, Key: []byte(q.jwtSecret)}, p, p, p, p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	check := func(path, mode string, want int) {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		if mode == "bearer" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if mode == "cookie" {
			req.Header.Set("Cookie", "releasetracker-access="+token)
		}
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", path, mode, res.Code, want, res.Body.String())
		}
	}
	check("/api/executors/1/history", "", 401)
	check("/api/executors/1/history", "bearer", 200)
	check("/api/executors/1/history", "cookie", 200)
	check("/api/executors/1/history?limit=bad", "bearer", 422)
	check("/api/executors/999/history", "bearer", 404)
	execQueue(t, q, `UPDATE settings SET value='78' WHERE key='system.admin_user_id'`)
	check("/api/executors/1/history", "bearer", 403)
	execQueue(t, q, `DELETE FROM sessions`)
	check("/api/executors/1/history", "bearer", 401)
}
