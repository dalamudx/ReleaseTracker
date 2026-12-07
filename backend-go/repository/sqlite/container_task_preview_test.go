package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	pool "github.com/dalamudx/ReleaseTracker/backend-go/usecase/runtimeconn"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testLiveContainerTask(t *testing.T, kind, cfg, name, id, image string, foreign bool) {
	t.Helper()
	q, token, _ := runExecutorFixture(t)
	ctx := t.Context()
	execQueue(t, q, `UPDATE runtime_connections SET type=?,config=? WHERE id=1`, kind, cfg)
	execQueue(t, q, `UPDATE executors SET runtime_type=?,target_ref=json_object('mode','container','container_name',?,'container_id',?),image_selection_mode='replace_tag_on_current_image',image_reference_mode='tag' WHERE id=1`, kind, name, id)
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.release_channels',json('[{"name":"stable","release_channel_key":"explicit","enabled":true}]')) WHERE id=10`)
	if err := q.transaction(ctx, func(tx *sql.Tx) error { return refreshSourceSelections(ctx, tx, 10, "2026-01-02") }); err != nil {
		t.Fatal(err)
	}
	task, err := q.RunExecutor(ctx, token, 1)
	if err != nil {
		t.Fatal(err)
	}
	clients := pool.New(q, rt.NewEngine)
	defer func() {
		if err := clients.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()
	read := func(ctx context.Context, executor, task int64) (deployplan.Evidence, error) {
		return q.ReviewContainerDeploymentTask(ctx, executor, task, kind, rt.ContainerAdmissionReader(clients, executor))
	}
	cl := take(t, q, "deploy", 1, task.ID)
	ev, err := read(ctx, 1, task.ID)
	if err != nil {
		t.Fatal("read queued container", err)
	}
	if ev.Configuration["current_image"] != image || len(ev.VersionEvidence) != 1 || ev.VersionEvidence[0]["service"] != nil || ev.VersionEvidence[0]["same_artifact"] != false || ev.VersionEvidence[0]["source_id"] != json.Number("10") {
		t.Fatal("wrong container or artifact proof")
	}
	b, err := json.Marshal(ev.ConfigurationDiff)
	if err != nil || !strings.Contains(string(b), "/create_config/image") || strings.Contains(string(b), "private-") {
		t.Fatal("unexpected public diff")
	}
	plan, err := q.StageDeployment(ctx, *cl, ev)
	if err != nil || plan == nil {
		t.Fatal("stage reviewed container", err)
	}
	if foreign {
		if plan.State != "blocked" || plan.Reason != "foreign_owner" {
			t.Fatal("foreign marker not blocked", plan.State, plan.Reason)
		}
		eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, task.ID)
		return
	}
	if plan.State != "pending" {
		t.Fatal("expected approvable plan", plan.State, plan.Reason)
	}
	approveLiveTask(t, q, token, task.ID, plan.ID, plan.Fingerprint, read)
	cl = take(t, q, "deploy", 1, task.ID)
	fresh, err := read(ctx, 1, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.VerifyDeploymentApproval(ctx, *cl, fresh); err != nil {
		t.Fatal("verify container approval", err)
	}
	eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, task.ID)
}
func TestDedicatedPodmanTaskApproval(t *testing.T) {
	dir := os.Getenv("RT_ENGINE_TARGET_DIR")
	if dir == "" {
		t.Skip("requires a dedicated Podman service")
	}
	if filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") {
		t.Fatal("invalid fixture directory")
	}
	cfg, err := json.Marshal(fields{"socket": "unix://" + filepath.Join(dir, "native.sock")})
	if err != nil {
		t.Fatal(err)
	}
	testLiveContainerTask(t, "podman", string(cfg), "approval", os.Getenv("RT_ENGINE_CONTAINER"), os.Getenv("RT_ENGINE_IMAGE"), false)
}
func testBoundContainerTask(t *testing.T, q *Queue, executor, task int64) {
	t.Helper()
	ctx := t.Context()
	calls := 0
	read := func(_ context.Context, m runtimeconn.Material, ref fields, key []byte, b deployplan.BoundServices) (deployplan.Evidence, error) {
		calls++
		v, ok := b[""]
		if !ok || len(b) != 1 || len(v.Proofs) != 0 || v.SourceImage != "scope/app11" || v.Digest != "sha256:000000000000000000000000000000000000000000000000000000000000009f" || v.Tag != "1.0" || ref["mode"] != "container" || m.Kind != "docker" || len(key) == 0 {
			t.Fatal("wrong single-container queue selection")
		}
		return deployplan.Evidence{Runtime: "fixture"}, nil
	}
	ev, err := q.ReviewContainerDeploymentTask(ctx, executor, task, "docker", read)
	if err != nil || ev.Runtime != "fixture" || calls != 1 {
		t.Fatal("bound task not reviewed", err, calls)
	}
	ev, err = q.ReviewContainerDeploymentTask(ctx, executor, task, "docker", func(c context.Context, m runtimeconn.Material, r fields, k []byte, b deployplan.BoundServices) (deployplan.Evidence, error) {
		ev, e := read(c, m, r, k, b)
		execQueue(t, q, `UPDATE tasks SET state='cancelled' WHERE id=?`, task)
		return ev, e
	})
	if err == nil || ev.Runtime != "" || calls != 2 {
		t.Fatal("stale task evidence returned", err, calls)
	}
}
