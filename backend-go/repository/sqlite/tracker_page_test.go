package sqlite_test

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/route"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

func TestReleasedTrackerPages(t *testing.T) {
	dir := os.Getenv("RT_MANAGEMENT_DB")
	if dir == "" {
		t.Skip("requires tracker-management admin response oracle")
	}
	var ref struct {
		Cases []struct {
			Skip, Limit int
			Search      string
			Page        map[string]any
		}
		Details              map[string]map[string]any
		History, Diagnostics []struct {
			URL  string
			Code int
			Body map[string]any
		}
		Missing map[string]any
	}
	raw, e := os.ReadFile(filepath.Join(dir, "admin.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &ref); e != nil || len(ref.Cases) != 16 || len(ref.Details) != 4 {
		t.Fatal(len(ref.Cases), e)
	}
	q, e := sqlite.OpenPreview(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	token, e := os.ReadFile(filepath.Join(dir, "access"))
	if e != nil {
		t.Fatal(e)
	}
	r := route.New(controller.Health{}, identity.Access{Reader: q, Key: q.JWTVerificationKey()}, q, q, q, q, slog.New(slog.NewTextHandler(io.Discard, nil)))
	get := func(path string, auth bool, code int, want map[string]any) {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		if auth {
			req.Header.Set("Authorization", "Bearer "+string(token))
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var got map[string]any
		if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil || w.Code != code {
			t.Fatalf("%s status %d want %d: %v", path, w.Code, code, e)
		}
		if want != nil && !reflect.DeepEqual(got, want) {
			for k, v := range want {
				if !reflect.DeepEqual(v, got[k]) {
					t.Fatalf("%s %s mismatch: got %v want %v", path, k, got[k], v)
				}
			}
			t.Fatal("unexpected fields", path)
		}
	}
	get("/api/trackers", false, 401, nil)
	for name, item := range ref.Details {
		path := "/api/trackers/" + url.PathEscape(name)
		get(path, true, 200, item)
		get(path+"/config", true, 200, item)
		get(path+"/config", false, 401, nil)
	}
	if len(ref.Diagnostics) != 12 {
		t.Fatal("diagnostic cases", len(ref.Diagnostics))
	}
	for _, s := range ref.Diagnostics {
		get(s.URL, true, s.Code, s.Body)
	}
	if len(ref.History) != 12 {
		t.Fatal("history cases", len(ref.History))
	}
	for _, s := range ref.History {
		get(s.URL, true, s.Code, s.Body)
	}
	get("/api/trackers/Alpha/releases/history", false, 401, nil)
	get("/api/trackers/missing/config", true, 404, ref.Missing)
	for _, c := range ref.Cases {
		v := url.Values{"skip": {strconv.Itoa(c.Skip)}, "limit": {strconv.Itoa(c.Limit)}, "search": {c.Search}}
		get("/api/trackers?"+v.Encode(), true, 200, c.Page)
	}
	get("/api/trackers?limit=bad", true, 422, nil)
}
