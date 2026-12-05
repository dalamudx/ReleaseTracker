package sqlite

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/trackermgmt"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func mutationFixture(t *testing.T, env string) (*Queue, string, func(string, string, []byte, int) fields) {
	t.Helper()
	root := os.Getenv(env)
	if root == "" {
		t.Skip("requires released management database")
	}
	dir := t.TempDir()
	for _, name := range []string{"releases.db", "system-secrets.json"} {
		v, e := os.ReadFile(filepath.Join(root, name))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, name), v, 0600); e != nil {
			t.Fatal(e)
		}
	}
	token, e := os.ReadFile(filepath.Join(root, "access"))
	if e != nil {
		t.Fatal(e)
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { q.Close() })
	r := gin.New()
	controller.RegisterTrackerWrites(r, uc.Admin{Store: q})
	return q, root, func(method, path string, body []byte, code int) fields {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+string(token))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var got fields
		if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil || w.Code != code {
			t.Fatalf("%s %s: %d %v want %d", method, path, w.Code, got, code)
		}
		return got
	}
}
func normalizedEdit(t *testing.T, in fields) fields {
	t.Helper()
	b, e := json.Marshal(in)
	if e != nil {
		t.Fatal(e)
	}
	var out fields
	if e = json.Unmarshal(b, &out); e != nil {
		t.Fatal(e)
	}
	var strip func(fields)
	strip = func(m fields) {
		for _, k := range []string{"created_at", "updated_at"} {
			if m[k] != nil {
				if _, _, e := legacyTime(str(m[k])); e != nil {
					t.Fatal(k, e)
				}
				delete(m, k)
			}
		}
		if rows, ok := m["sources"].([]any); ok {
			for _, s := range rows {
				strip(s.(fields))
			}
		}
	}
	strip(out)
	return out
}
func TestReleasedTrackerEdits(t *testing.T) {
	q, root, send := mutationFixture(t, "RT_MANAGEMENT_DB")
	var oracle struct {
		Edits []struct {
			Label, Method, Path string
			Code                int
			Input               json.RawMessage
			Body                fields
		}
	}
	b, e := os.ReadFile(filepath.Join(root, "admin.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(b, &oracle); e != nil || len(oracle.Edits) != 8 {
		t.Fatal(e, len(oracle.Edits))
	}
	for _, x := range oracle.Edits {
		var got fields
		if x.Method == "GET" {
			e = q.transaction(t.Context(), func(tx *sql.Tx) error {
				var err error
				got, err = trackerDetail(t.Context(), tx, "editable")
				return err
			})
			if x.Code == 404 {
				if e == nil {
					t.Fatal("deleted tracker reappeared")
				}
				continue
			}
			if e != nil {
				t.Fatal(e)
			}
		} else if x.Label == "invalid-pattern" {
			send(x.Method, x.Path, x.Input, 422)
			eqQuery(t, q, "3", `SELECT fetch_limit FROM trackers WHERE name='editable'`)
			continue
		} else {
			got = send(x.Method, x.Path, x.Input, x.Code)
		}
		if !reflect.DeepEqual(normalizedEdit(t, got), normalizedEdit(t, x.Body)) {
			t.Fatalf("%s got %v want %v", x.Label, got, x.Body)
		}
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
func TestReleasedRemovalConflict(t *testing.T) {
	q, root, send := mutationFixture(t, "RT_REMOVAL_DB")
	body, e := os.ReadFile(filepath.Join(root, "edit.json"))
	if e != nil {
		t.Fatal(e)
	}
	const path = "/api/trackers/removal"
	state := func() string {
		t.Helper()
		var result string
		e := q.transaction(t.Context(), func(tx *sql.Tx) error {
			v, e := trackerDetail(t.Context(), tx, "removal")
			if e != nil {
				return e
			}
			b, e := json.Marshal(v)
			result = string(b)
			return e
		})
		if e != nil {
			t.Fatal(e)
		}
		return result
	}
	before := state()
	for _, method := range []string{"PUT", "DELETE"} {
		got := send(method, path, body, 409)
		want := []any{fields{"id": float64(1), "name": "bound-to-nginx"}}
		if !reflect.DeepEqual(got["executors"], want) || state() != before {
			t.Fatal(method, got)
		}
		eqQuery(t, q, "1", `SELECT enabled FROM executors WHERE id=1 AND tracker_source_id=(SELECT id FROM aggregate_tracker_sources WHERE source_key='a')`)
		eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
	}
	execQueue(t, q, `UPDATE executors SET tracker_source_id=(SELECT id FROM aggregate_tracker_sources WHERE source_key='b') WHERE id=1`)
	send("PUT", path, body, 200)
	eqQuery(t, q, "0", `SELECT count(*) FROM aggregate_tracker_sources WHERE source_key='a'`)
	send("DELETE", path, nil, 409)
	execQueue(t, q, `DELETE FROM executors WHERE id=1`)
	send("DELETE", path, nil, 200)
	eqQuery(t, q, "0", `SELECT count(*) FROM aggregate_trackers WHERE name='removal'`)
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
