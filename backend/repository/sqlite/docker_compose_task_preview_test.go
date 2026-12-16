package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	pool "github.com/dalamudx/ReleaseTracker/backend/usecase/deployenv"
)

func TestDedicatedComposeTaskApproval(t *testing.T) {
	socket := os.Getenv("RT_COMPOSE_REVIEW_SOCKET")
	kind := os.Getenv("RT_ENGINE_KIND")
	if socket == "" {
		t.Skip("requires the dedicated Compose review project")
	}
	q, token, _ := runExecutorFixture(t)
	ctx := t.Context()
	execQueue(t, q, `UPDATE deployment_environments SET type=?,config=json_object('socket',?) WHERE id=1`, kind, socket)
	execQueue(t, q, `UPDATE executors SET deployment_environment_type=? WHERE id=1`, kind)
	execQueue(t, q, `UPDATE executors SET tracker_source_id=NULL,channel_name=NULL,target_ref='{"mode":"docker_compose","project":"review"}',image_selection_mode='replace_tag_on_current_image',image_reference_mode='tag' WHERE id=1; INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'api',10,'stable','now','now'); UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.release_channels',json('[{"name":"stable","release_channel_key":"explicit","enabled":true}]')) WHERE id=10`)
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
		return q.ReviewComposeTask(ctx, executor, task, kind, rt.ContainerAdmissionReader(clients, executor))
	}
	cl := take(t, q, "deploy", 1, task.ID)
	ev, err := read(ctx, 1, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ev.Markers) != 3 || len(ev.VersionEvidence) != 1 || ev.VersionEvidence[0]["service"] != "api" || ev.VersionEvidence[0]["same_artifact"] != false {
		t.Fatal("incorrect members or target proof")
	}
	diff, err := json.Marshal(ev.ConfigurationDiff)
	prefix := ""
	if kind == "docker" {
		prefix = "review-"
	}
	if err != nil || !strings.Contains(string(diff), prefix+"api-1/create_config/image") || !strings.Contains(string(diff), prefix+"api-2/create_config/image") || strings.Contains(string(diff), "worker") {
		t.Fatal("unexpected public diff", string(diff), err)
	}
	plan, err := q.StageDeployment(ctx, *cl, ev)
	if err != nil || plan == nil || plan.State != "pending" {
		t.Fatal("stage group", err, plan)
	}
	approveLiveTask(t, q, token, task.ID, plan.ID, plan.Fingerprint, read)
	cl = take(t, q, "deploy", 1, task.ID)
	fresh, err := read(ctx, 1, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.VerifyDeploymentApproval(ctx, *cl, fresh); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, task.ID)
	reader := rt.ContainerAdmissionReader(clients, 1)
	stale, err := q.ReviewComposeTask(ctx, 1, task.ID, kind, func(ctx context.Context, m deployenv.Material, ref fields, key []byte, b deployplan.BoundServices) (deployplan.Evidence, error) {
		v, err := reader(ctx, m, ref, key, b)
		if err != nil {
			t.Fatal(err)
		}
		execQueue(t, q, `UPDATE executor_service_bindings SET service='worker' WHERE executor_id=1`)
		return v, nil
	})
	if err == nil || stale.Runtime != "" {
		t.Fatal("returned group evidence after rebinding")
	}
}
