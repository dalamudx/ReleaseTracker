package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/gin-gonic/gin"
)

func TestExecutorConfigurationRuntime(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.Header.Get("X-API-Key") != "fixture-token" || r.URL.Query().Get("endpointId") != "1" {
			t.Error("unexpected request")
		}
		switch r.URL.Path {
		case "/api/stacks/2":
			w.Write([]byte(`{"Type":2}`))
		case "/api/stacks/2/file":
			json.NewEncoder(w).Encode(fields{"StackFileContent": "services: {a: {image: nginx:1}, b: {image: nginx:1}, build: {build: .}}"})
		default:
			t.Error("unexpected route")
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,enabled,config,secrets,created_at,updated_at) VALUES(20,'fixture','portainer',1,json_object('base_url',?,'endpoint_id',1),'{"api_key":"fixture-token"}','now','now')`, srv.URL)
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(20,'edit','now','now');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(20,'edit','portainer',20,'edit',0,'immediate','{"mode":"portainer_stack","endpoint_id":1,"stack_id":2,"stack_name":"fixture","stack_type":"standalone"}','now','now')`)
	read := runtimeprobe.ConfigurationImages
	route := gin.New()
	controller.RegisterExecutorConfiguration(route, q, func(ctx context.Context, m deployenv.Material, ref map[string]any) (fields, error) {
		return read(ctx, m, ref)
	})
	get := func(want int) fields {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/executors/20/config", nil)
		req.AddCookie(&http.Cookie{Name: "releasetracker-access", Value: token})
		rec := httptest.NewRecorder()
		route.ServeHTTP(rec, req)
		var result fields
		if rec.Code != want || json.Unmarshal(rec.Body.Bytes(), &result) != nil || strings.Contains(rec.Body.String(), "fixture-token") {
			t.Fatal("unexpected configuration response", rec.Code)
		}
		return result
	}
	result := get(200)
	images := result["current_images"].(fields)
	if calls.Load() != 2 || result["current_image"] != "nginx:1" || len(images) != 3 || images["a"] != "nginx:1" || images["b"] != "nginx:1" || images["build"] != nil {
		t.Fatal(result, calls.Load())
	}
	read = func(context.Context, deployenv.Material, map[string]any) (fields, error) {
		return fields{"a": "one", "b": "two"}, nil
	}
	if r := get(200); r["current_image"] != nil || len(r["current_images"].(fields)) != 2 {
		t.Fatal(r)
	}
	read = func(context.Context, deployenv.Material, map[string]any) (fields, error) {
		return fields{"a": "partial"}, errors.New("private error")
	}
	if r := get(200); r["current_image"] != nil || len(r["current_images"].(fields)) != 0 {
		t.Fatal(r)
	}
	read = func(context.Context, deployenv.Material, map[string]any) (fields, error) {
		execQueue(t, q, `UPDATE executors SET name='changed' WHERE id=20`)
		return fields{"a": "old"}, nil
	}
	if r := get(200); r["name"] != "changed" || len(r["current_images"].(fields)) != 0 {
		t.Fatal(r)
	}
	read = func(context.Context, deployenv.Material, map[string]any) (fields, error) {
		execQueue(t, q, `UPDATE deployment_environments SET secrets='{"api_key":"rotated"}' WHERE id=20`)
		return fields{"a": "old"}, nil
	}
	if r := get(200); len(r["current_images"].(fields)) != 0 {
		t.Fatal(r)
	}
	read = func(context.Context, deployenv.Material, map[string]any) (fields, error) {
		execQueue(t, q, `DELETE FROM sessions`)
		return fields{"a": "revoked"}, nil
	}
	get(401)
	read = func(context.Context, deployenv.Material, map[string]any) (fields, error) {
		t.Fatal("revoked session reached runtime")
		return nil, nil
	}
	get(401)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
}
