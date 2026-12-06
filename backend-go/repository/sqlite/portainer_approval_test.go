package sqlite

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/fernet/fernet-go"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func boundStackTask(t *testing.T, base, key string, endpoint, stack int64) (*Queue, string, int64) {
	t.Helper()
	q, token, _ := runExecutorFixture(t)
	secret, e := fernet.EncryptAndSign([]byte(key), q.key)
	if e != nil {
		t.Fatal(e)
	}
	sec, _ := json.Marshal(fields{"api_key": string(secret)})
	cfg, _ := json.Marshal(fields{"base_url": base, "endpoint_id": endpoint})
	ref, _ := json.Marshal(fields{"mode": "portainer_stack", "endpoint_id": endpoint, "stack_id": stack, "stack_name": "rt-owned-stack", "stack_type": "standalone"})
	execQueue(t, q, `INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(99,'fixture','portainer_runtime','',?,'now','now')`, string(sec))
	execQueue(t, q, `UPDATE runtime_connections SET type='portainer',config=?,credential_id=99 WHERE id=1`, string(cfg))
	execQueue(t, q, `UPDATE executors SET runtime_type='portainer',tracker_source_id=NULL,channel_name=NULL,target_ref=?,image_selection_mode='replace_tag_on_current_image' WHERE id=1`, string(ref))
	execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'api',10,'stable','now','now')`)
	r, e := q.RunExecutor(t.Context(), token, 1)
	if e != nil {
		t.Fatal("enqueue", e)
	}
	return q, token, r.ID
}

func TestStackTaskRebindDuringReview(t *testing.T) {
	q, _, id := boundStackTask(t, "http://127.0.0.1:1234", "fixture", 1, 2)
	calls := 0
	read := func(_ context.Context, _ runtimeconn.Material, _ fields, _ []byte, b deployplan.BoundServices) (deployplan.Evidence, error) {
		calls++
		if len(b) != 1 || b["api"].Tag != "1.0" {
			t.Fatal("unexpected queue binding")
		}
		execQueue(t, q, `UPDATE executor_service_bindings SET service='worker'`)
		return deployplan.Evidence{Runtime: "stale"}, nil
	}
	for range 2 {
		v, e := q.ReviewStackDeploymentTask(t.Context(), 1, id, read)
		if e == nil || v.Runtime != "" {
			t.Fatal("returned stale evidence")
		}
	}
	if calls != 1 {
		t.Fatal("stale task reached runtime", calls)
	}
}

func TestStackTaskWriteScope(t *testing.T) {
	for _, tc := range []struct {
		name    string
		current fields
		allowed bool
	}{
		{"complete", fields{"api": "example:0.9"}, true}, {"partial", fields{"api": "example:0.9", "worker": "example:0.9"}, false}, {"different service", fields{"worker": "example:0.9"}, false}, {"unknown inventory", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, token, id := boundStackTask(t, "http://127.0.0.1:1234", "fixture", 1, 2)
			ctx := t.Context()
			cl := take(t, q, "deploy", 1, id)
			ev := deployplan.Evidence{Runtime: "fixture", Target: "stack", Recovery: "stack_config", Configuration: fields{"current_services": tc.current}}
			plan, e := q.StageDeployment(ctx, *cl, ev)
			if e != nil || plan == nil {
				t.Fatal("stage", e)
			}
			if e = q.ApproveReviewedDeployment(ctx, token, id, plan.ID, plan.Fingerprint, ev); e != nil {
				t.Fatal(e)
			}
			cl = take(t, q, "deploy", 1, id)
			if _, e = q.StartAttempt(ctx, *cl); e != nil {
				t.Fatal(e)
			}
			run, e := q.PrepareDeploymentRun(ctx, *cl, ev)
			if e != nil {
				t.Fatal(e)
			}
			_, e = q.CheckpointDeploymentWrite(ctx, *cl, run, ev, json.RawMessage(`{"fixture":true}`))
			if tc.allowed {
				if e != nil {
					t.Fatal(e)
				}
				eqQuery(t, q, "true", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, id)
			} else {
				if e != errWriteBlocked {
					t.Fatal("unexpected write result", e)
				}
				eqQuery(t, q, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, id)
			}
		})
	}
}
func TestOwnedPortainerQueueApproval(t *testing.T) {
	dir := os.Getenv("RT_PORTAINER_DIR")
	if dir == "" {
		t.Skip("requires dedicated Portainer")
	}
	if os.Getenv("RT_RUN_REAL_PORTAINER_TESTS") != "1" || filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") {
		t.Fatal("invalid test scope")
	}
	b, e := os.ReadFile(filepath.Join(dir, "fixture.json"))
	if e != nil {
		t.Fatal(e)
	}
	var v struct {
		Base, Key       string
		Endpoint, Stack int64
	}
	if json.Unmarshal(b, &v) != nil {
		t.Fatal("invalid fixture")
	}
	u, e := url.Parse(v.Base)
	if e != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Scheme != "http" {
		t.Fatal("invalid fixture endpoint")
	}
	q, token, id := boundStackTask(t, v.Base, v.Key, v.Endpoint, v.Stack)
	read := func(ctx context.Context, executor, task int64) (deployplan.Evidence, error) {
		return q.ReviewStackDeploymentTask(ctx, executor, task, rt.ReadStackAdmission)
	}
	ctx := t.Context()
	cl := take(t, q, "deploy", 1, id)
	ev, e := read(ctx, 1, id)
	if e != nil {
		t.Fatal("read actual stack", e)
	}
	b, e = json.Marshal(ev.ConfigurationDiff)
	if e != nil || !strings.Contains(string(b), "/compose/services/api/image") || strings.Contains(string(b), "/worker/") {
		t.Fatal("not a single-service change")
	}
	plan, e := q.StageDeployment(ctx, *cl, ev)
	if e != nil || plan == nil || plan.State != "pending" {
		t.Fatal("stage", e)
	}
	approveLiveTask(t, q, token, id, plan.ID, plan.Fingerprint, read)
	cl = take(t, q, "deploy", 1, id)
	fresh, e := read(ctx, 1, id)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = q.VerifyDeploymentApproval(ctx, *cl, fresh); e != nil {
		t.Fatal("approval did not survive claim", e)
	}
	eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, id)
	if n, e := q.StartAttempt(ctx, *cl); n != 1 || e != nil {
		t.Fatal("start attempt", e)
	}
	run, e := q.PrepareDeploymentRun(ctx, *cl, fresh)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = q.CheckpointDeploymentWrite(ctx, *cl, run, fresh, json.RawMessage(`{"fixture":true}`)); e != errWriteBlocked {
		t.Fatal("partial Stack reached write checkpoint", e)
	}
	eqQuery(t, q, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, id)
	t.Log("approved one selected service; the queue refused a whole-Stack write before recording a mutation")
}
