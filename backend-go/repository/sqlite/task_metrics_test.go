package sqlite

import (
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/tasklist"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/source"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestUpstreamFailureAndBoundedMetrics(t *testing.T) {
	const private = "synthetic-secret-never-public"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, r.Header.Get("Authorization"), 401) }))
	defer server.Close()
	req, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/?code="+private, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+private)
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	code := source.RegistryTagListFailure(resp.StatusCode)
	if code != "registry_authentication_failed" {
		t.Fatal("registry auth failure lost")
	}
	for status, want := range map[int]string{403: "registry_access_denied", 404: "registry_repository_not_found", 429: "upstream_http_429", 503: "upstream_http_503", 0: "fetch_failed"} {
		if source.RegistryTagListFailure(status) != want {
			t.Fatal("wrong code", status)
		}
	}
	dir, _ := fixture(t)
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	seed, err := os.ReadFile("../../compat/taskpage/seed.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(seed)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE tasks SET error_code=? WHERE id=11`, code); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(200000, 500000000)
	cutoff := float64(200000-86400) + 0.5
	for i, v := range []struct{ code, finished any }{{code, cutoff}, {private, cutoff}, {"upstream_connection_failed", cutoff}, {"upstream_unreachable", cutoff}, {"upstream_timeout", cutoff - 0.25}, {nil, cutoff}, {"security_validation_failed", nil}, {"upstream_tls_failed", cutoff}} {
		if _, err = db.Exec(`INSERT INTO task_attempts(task_id,attempt,owner,started_at,finished_at,state,error_code) VALUES(11,?,'fixture',0,?,'failed',?)`, i+1, v.finished, v.code); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := OpenPreview(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	counts, err := p.TaskErrorCounts(t.Context(), now)
	if err != nil || !reflect.DeepEqual(counts, map[[2]string]int64{{"fetch", "other"}: 2, {"fetch", "upstream_unreachable"}: 2, {"fetch", "upstream_tls_failed"}: 1}) {
		t.Fatal("unbounded or incorrect bucket", err)
	}
	items, _, err := p.ListTasks(t.Context(), tasklist.Filter{Search: "Preview item 11", Limit: 1})
	if err != nil || len(items) != 1 || items[0].ErrorCode == nil || *items[0].ErrorCode != code {
		t.Fatal("task missing safe error code", err)
	}
	wire, err := json.Marshal(items)
	if err != nil || strings.Contains(string(wire), private) || items[0].Result != nil {
		t.Fatal("upstream response escaped into task")
	}
}
