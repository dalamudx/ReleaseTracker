package sqlite

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/route"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

func TestExecutorConfigSPA(t *testing.T) {
	q, root, _ := mutationFixture(t, "RT_EXECUTOR_UI_DB")
	var reads atomic.Int32
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/containers/unused/json" {
			t.Error("unexpected runtime request", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		reads.Add(1)
		io.WriteString(w, `{"Config":{"Image":"nginx:ui-fixture"}}`)
	}))
	defer engine.Close()
	u, err := url.Parse(engine.URL)
	if err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE runtime_connections SET config=json_object('socket',?) WHERE id=1`, "tcp://localhost:"+u.Port())
	router, access := managementSPARouter(q)
	controller.RegisterExecutorConfiguration(router, q, runtimeprobe.ConfigurationImages)
	controller.RegisterExecutorHistoryWrites(router, q)
	for path, name := range map[string]string{"/api/settings": "settings", "/api/runtime-connections": "connections"} {
		router.GET(path, controller.ReadAccess(access, true), func(c *gin.Context) { c.File(filepath.Join(root, "executor-picker-"+name+".json")) })
	}
	runManagementSPA(t, root, router, "executor")
	if reads.Load() < 1 {
		t.Fatal("missing runtime read")
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "13", `SELECT count(*) FROM executor_run_history WHERE executor_id=1`)
	eqQuery(t, q, "1", `SELECT count(*) FROM executor_run_history WHERE executor_id=2`)
}

func TestTaskCommandsSPA(t *testing.T) {
	q, root, _ := mutationFixture(t, "RT_TASK_UI_DB")
	router, _ := managementSPARouter(q)
	controller.RegisterTaskCommands(router, q)
	runManagementSPA(t, root, router, "tasks")
	eqQuery(t, q, "cancelled", `SELECT state FROM tasks WHERE id=1`)
	eqQuery(t, q, "failed", `SELECT state FROM tasks WHERE id=10`)
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE id>10 AND kind='fetch' AND state='queued' AND attempts=0`)
}

func TestSnapshotManagementSPA(t *testing.T) {
	q, root, _ := mutationFixture(t, "RT_SNAPSHOT_UI_DB")
	router, _ := managementSPARouter(q)
	controller.RegisterSnapshotReads(router, q)
	controller.RegisterSnapshotLocks(router, q)
	controller.RegisterKubeRollback(router, q, nil)
	runManagementSPA(t, root, router, "snapshots")
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_snapshots WHERE locked`)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
}
func TestDockerLiveReviewSPA(t *testing.T) {
	q, root, _ := mutationFixture(t, "RT_DOCKER_REVIEW_DB")
	router, _ := managementSPARouter(q)
	controller.RegisterSnapshotReads(router, q)
	controller.RegisterKubeRollback(router, q, runtimeprobe.ReadKubeRecovery)
	runManagementSPA(t, root, router, "docker-review")
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
}
func managementSPARouter(q *Queue) (*gin.Engine, identity.Access) {
	p := &Preview{db: q.db}
	access := identity.Access{Reader: sessionQueries{q.db}, Key: []byte(q.jwtSecret)}
	return route.New(controller.Health{}, access, p, p, p, p, slog.New(slog.NewTextHandler(io.Discard, nil))).(*gin.Engine), access
}

func runManagementSPA(t *testing.T, root string, router *gin.Engine, scenario string) {
	t.Helper()
	spa := filepath.Join(root, "spa")
	assets := http.FileServer(http.Dir(spa))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			router.ServeHTTP(w, r)
			return
		}
		if filepath.Ext(r.URL.Path) == "" {
			http.ServeFile(w, r, filepath.Join(spa, "index.html"))
			return
		}
		assets.ServeHTTP(w, r)
	}))
	defer srv.Close()
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", filepath.Join(repo, "backend-go/compat/management/executor-browser.cjs"), srv.URL, root, scenario)
	cmd.Dir = repo
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser: %s: %v", b, err)
	}
}
