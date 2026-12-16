package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter"
	"github.com/gin-gonic/gin"
)

func verifyRuntimeTargetHTTP(t *testing.T, q *Queue, token string, want []fields) {
	t.Helper()
	r := gin.New()
	controller.RegisterRuntimeTargets(r, q, adapter.DiscoverTargets)
	req := httptest.NewRequest("GET", "/api/executors/deployment-environments/1/targets", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var v struct {
		Items []fields
		Total int
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Total != len(want) || !reflect.DeepEqual(v.Items, want) {
		t.Fatal("real runtime target HTTP result differs", w.Code)
	}
}

func TestDedicatedEngineTargetHTTP(t *testing.T) {
	root := os.Getenv("RT_ENGINE_TARGET_DIR")
	if root == "" {
		t.Skip("requires an isolated native engine")
	}
	if filepath.Dir(root) != "/data/temp" || !strings.HasPrefix(filepath.Base(root), "pi-task.") {
		t.Fatal("invalid fixture directory")
	}
	kind := os.Getenv("RT_ENGINE_KIND")
	socket := "native.sock"
	if kind == "docker" {
		socket = "socket/docker.sock"
	} else if kind != "podman" {
		t.Fatal("invalid fixture kind")
	}
	id, image := os.Getenv("RT_ENGINE_CONTAINER"), os.Getenv("RT_ENGINE_IMAGE")
	if len(id) != 64 || image == "" {
		t.Fatal("invalid fixture inventory")
	}
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	cfg, _ := json.Marshal(fields{"socket": "unix://" + filepath.Join(root, socket)})
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'test',?,1,?,'now','now')`, kind, string(cfg))
	verifyRuntimeTargetHTTP(t, q, token, []fields{{"deployment_environment_type": kind, "name": "fixture", "image": image, "target_ref": fields{"mode": "container", "container_name": "fixture", "container_id": id}}, {"deployment_environment_type": kind, "name": "group", "image": image, "target_ref": fields{"mode": "docker_compose", "project": "group", "service_count": float64(1), "services": []any{fields{"service": "api", "replica_count": float64(1), "image": image}}}}})
	eqQuery(t, q, "0", `SELECT COUNT(*) FROM tasks`)
	t.Run("bound task review", func(t *testing.T) {
		testLiveContainerTask(t, kind, string(cfg), "fixture", id, image, kind == "podman")
	})
}
func TestRuntimeTargetHTTP(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(10,'test','portainer',1,'{}','now','now')`)
	calls := 0
	mode := ""
	r := gin.New()
	controller.RegisterRuntimeTargets(r, q, func(ctx context.Context, m deployenv.Material, ns *string) ([]fields, error) {
		calls++
		switch mode {
		case "rotate":
			execQueue(t, q, `UPDATE deployment_environments SET config='{"endpoint_id":2}' WHERE id=10`)
		case "revoke":
			execQueue(t, q, `DELETE FROM sessions`)
		case "fail":
			return nil, errors.New("private-upstream-error")
		}
		return []fields{{"name": "private-target"}}, nil
	})
	for _, tc := range []struct {
		path, mode  string
		want, reads int
	}{{"10/targets", "", 200, 1}, {"missing/targets", "", 422, 0}, {"9/targets", "", 404, 0}, {"10/targets?namespace=", "", 422, 0}, {"10/targets?namespace=test", "", 400, 0}, {"10/targets", "fail", 400, 1}, {"10/targets", "rotate", 409, 1}, {"10/targets", "revoke", 401, 1}, {"10/targets", "", 401, 0}} {
		mode = tc.mode
		before := calls
		req := httptest.NewRequest("GET", "/api/executors/deployment-environments/"+tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.want || calls-before != tc.reads || strings.Contains(w.Body.String(), "private-target") != (tc.want == 200) || strings.Contains(w.Body.String(), "private-upstream-error") {
			t.Fatalf("%s %s: status %d, runtime calls %d", tc.path, mode, w.Code, calls-before)
		}
	}
	eqQuery(t, q, "0", `SELECT COUNT(*) FROM tasks`)
}
