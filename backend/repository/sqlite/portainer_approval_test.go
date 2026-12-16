package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	pool "github.com/dalamudx/ReleaseTracker/backend/usecase/deployenv"
	"github.com/fernet/fernet-go"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func boundStackTask(t *testing.T, base, key string, endpoint, stack int64) (*Queue, string, int64) {
	return stackTaskFixture(t, base, key, endpoint, stack, "", "", false)
}
func stackTaskFixture(t *testing.T, base, key string, endpoint, stack int64, digest, tag string, full bool) (*Queue, string, int64) {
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
	execQueue(t, q, `UPDATE deployment_environments SET type='portainer',config=?,credential_id=99 WHERE id=1`, string(cfg))
	execQueue(t, q, `UPDATE executors SET deployment_environment_type='portainer',tracker_source_id=NULL,channel_name=NULL,target_ref=?,image_selection_mode='replace_tag_on_current_image' WHERE id=1`, string(ref))
	execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'api',10,'stable','now','now')`)
	if digest != "" {
		if full {
			execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'worker',10,'stable','now','now')`)
		}
		execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.registry','docker.m.daocloud.io','$.image','library/alpine') WHERE id=10;UPDATE executors SET image_selection_mode='use_tracker_image_and_tag' WHERE id=1`)
		if !full {
			execQueue(t, q, `UPDATE executors SET image_reference_mode='tag' WHERE id=1`)
		}
		if e = q.transaction(t.Context(), func(tx *sql.Tx) error {
			c := selection.Candidate{Release: discovery.Release{Tag: tag, Name: tag, Version: tag, Commit: &digest}, Kind: "container", Digest: &digest}
			if e := saveCandidates(t.Context(), tx, 10, "container", []string{tag}, []selection.Candidate{c}, "2026-01-02"); e != nil {
				return e
			}
			return refreshSourceSelections(t.Context(), tx, 10, "2026-01-02")
		}); e != nil {
			t.Fatal(e)
		}
	}
	execQueue(t, q, `UPDATE executors SET health_check='{"readiness_enabled":true,"use_system_readiness_defaults":false,"readiness_timeout_seconds":90,"readiness_interval_seconds":1,"readiness_stable_seconds":1}' WHERE id=1`)
	r, e := q.RunExecutor(t.Context(), token, 1)
	if e != nil {
		t.Fatal("enqueue", e)
	}
	return q, token, r.ID
}

func TestStackReviewCredentialRotation(t *testing.T) {
	started := make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/api/stacks/2" {
			t.Error("unexpected Stack request")
		}
		switch {
		case n == 1 && r.Header.Get("X-API-Key") == "fixture-before":
			close(started)
			<-r.Context().Done()
		case n == 2 && r.Header.Get("X-API-Key") == "fixture-after":
			http.Error(w, "private endpoint detail", http.StatusForbidden)
		default:
			t.Error("unexpected request or credential generation")
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	q, _, task := boundStackTask(t, server.URL, "fixture-before", 1, 2)
	clients := pool.New(q, rt.NewPortainer)
	defer func() {
		cancel()
		if err := clients.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	read := rt.StackAdmissionReader(clients, 1)
	old, err := q.RuntimeMaterial(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := q.ReviewStackDeploymentTask(ctx, 1, task, read); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal("initial read did not reach Stack", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	key, err := fernet.EncryptAndSign([]byte("fixture-after"), q.key)
	if err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE credentials SET secrets=json_set(secrets,'$.api_key',?) WHERE id=99`, string(key))
	if _, err := read(ctx, old, nil, nil, nil); err != pool.ErrRetired || calls.Load() != 1 {
		t.Fatal("old task inputs reached runtime", err)
	}
	if _, err := q.ReviewStackDeploymentTask(ctx, 1, task, read); err != rt.ErrAuth {
		t.Fatal("rotated credential not used, or private upstream error propagated", err)
	}
	execQueue(t, q, `UPDATE deployment_environments SET enabled=0 WHERE id=1`)
	if _, err := q.ReviewStackDeploymentTask(ctx, 1, task, read); err == nil || calls.Load() != 2 {
		t.Fatal("disabled connection reached runtime")
	}
	select {
	case err := <-done:
		t.Fatal("rotation interrupted borrowed client", err)
	default:
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatal("cancelled read returned a result", err)
	}
	eqQuery(t, q, "queued:0", `SELECT state||':'||attempts FROM tasks WHERE id=?`, task)
}
func TestStackTaskRebindDuringReview(t *testing.T) {
	q, _, id := boundStackTask(t, "http://127.0.0.1:1234", "fixture", 1, 2)
	calls := 0
	read := func(_ context.Context, _ deployenv.Material, _ fields, _ []byte, b deployplan.BoundServices) (deployplan.Evidence, error) {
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
			if e != errWriteBlocked {
				t.Fatal("generic write accepted a Stack task", e)
			}
			apply := func(ctx context.Context, _ deployenv.Material, ref fields, _ []byte, _ deployplan.BoundServices, _ map[string]string, point deployplan.StackCheckpoint) error {
				members := fields{}
				for name, img := range tc.current {
					members[name] = fields{"image": img, "image_id": "sha256:" + strings.Repeat("a", 64)}
				}
				return point(ctx, ev, fields{"deployment_environment_type": "portainer", "stack_type": "standalone", "project_name": ref["stack_name"], "stack_name": ref["stack_name"], "stack_id": ref["stack_id"], "endpoint_id": ref["endpoint_id"], "stack_file": "services: {}", "recovery_evidence": fields{"engine_id": "fixture", "services": members}}, fields{"kind": "portainer_stack", "containers": fields{}})
			}
			if tc.allowed {
				execQueue(t, q, `CREATE TRIGGER reject_stack_snapshot BEFORE INSERT ON executor_snapshots BEGIN SELECT RAISE(ABORT,'fixture'); END`)
				if _, e = q.SubmitStackDeployment(ctx, *cl, run, apply); e == nil {
					t.Fatal("write allowed without safety snapshot")
				}
				eqQuery(t, q, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, id)
				eqQuery(t, q, "0", `SELECT count(*) FROM executor_snapshots WHERE executor_run_id=?`, run)
				execQueue(t, q, `DROP TRIGGER reject_stack_snapshot`)
			}
			w, e := q.SubmitStackDeployment(ctx, *cl, run, apply)
			if tc.allowed {
				if e != nil {
					t.Fatal(e)
				}
				eqQuery(t, q, "true", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, id)
				if e = q.HandoffReadiness(ctx, w, Submission{Target: fields{"foreign": true}, Diagnostics: fields{"services": []any{}}}); e != nil {
					t.Fatal(e)
				}
				eqQuery(t, q, "fixture:api:1", `SELECT json_extract(verification,'$.readiness_context.engine_id')||':'||json_extract(verification,'$.services[0].service')||':'||(json_extract(verification,'$.target.foreign') IS NULL) FROM deployment_observations WHERE task_id=?`, id)
				probe := q.StackDeploymentReadiness(func(_ context.Context, _ deployenv.Material, _, _ fields) (fields, fields, error) {
					execQueue(t, q, `UPDATE executor_service_bindings SET service='other' WHERE executor_id=1`)
					return fields{"kind": "portainer_stack"}, fields{}, nil
				})
				var conf, verification string
				if e = q.db.QueryRow(`SELECT executor_config,verification FROM deployment_observations WHERE task_id=?`, id).Scan(&conf, &verification); e != nil {
					t.Fatal(e)
				}
				executor, _ := materialJSON(&conf)
				v, _ := materialJSON(&verification)
				if got, err := probe(ctx, executor, fields{}); err != nil || got["outcome"] != "unsupported" {
					t.Fatal("missing Stack evidence should stop the probe", got, err)
				}
				// A scheduled check must still read the submission after the deployment has settled.
				execQueue(t, q, `UPDATE tasks SET state='succeeded' WHERE id=?`, id)
				execQueue(t, q, `UPDATE deployment_observations SET state='completed',outcome='healthy' WHERE task_id=?`, id)
				execQueue(t, q, `UPDATE executor_run_history SET status='success' WHERE id=?`, run)
				execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.runtime_health_interval_seconds','300','now')`)
				reads := 0
				watch := q.StackDeploymentReadiness(func(_ context.Context, _ deployenv.Material, _, point fields) (fields, fields, error) {
					reads++
					if point["engine_id"] != "fixture" {
						t.Fatal("watch did not use submitted stack")
					}
					return fields{"kind": "portainer_stack"}, fields{}, nil
				})
				if saved, err := q.CheckRuntimeHealth(ctx, id, watch); !saved || err != nil || reads != 1 {
					t.Fatal("stack watch", saved, err, reads)
				}
				// Only an active recheck may reuse a failed deployment's submission.
				execQueue(t, q, `UPDATE executor_run_history SET status='failed' WHERE id=?`, run)
				execQueue(t, q, `UPDATE tasks SET state='failed' WHERE id=?`, id)
				execQueue(t, q, `UPDATE deployment_observations SET state='completed',outcome='timeout' WHERE task_id=?`, id)
				if _, err := probe(ctx, executor, v); err == nil {
					t.Fatal("inactive observation authorized a read")
				}
				execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,payload,state,max_retries,due_at,created_at,updated_at,result)
					SELECT id+1,'recover','readiness:'||(id+1),'recheck','fixture',json_object('action','readiness_recheck','executor_id',1,'observation_task_id',id),'running',0,0,0,0,json_set(result,'$.readiness_recheck',json('true')) FROM tasks WHERE id=?`, id)
				execQueue(t, q, `INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at)
					SELECT task_id+1,run_id,executor_id,resource_scope,executor_config,verification,json_set(finalization,'$.recheck_of',task_id),0,60,0 FROM deployment_observations WHERE task_id=?`, id)
				if got, err := probe(ctx, executor, v); err != errPayloadChanged || got != nil {
					t.Fatal("accepted stale Stack read after rebind", err)
				}
				eqQuery(t, q, "other", `SELECT service FROM executor_service_bindings WHERE executor_id=1`)
			} else {
				if e != errWriteBlocked {
					t.Fatal("unexpected write result", e)
				}
				eqQuery(t, q, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, id)
			}
		})
	}
}
func TestStackCandidateReceiptsAreOrdered(t *testing.T) {
	q, _, id := boundStackTask(t, "http://127.0.0.1:1234", "fixture", 1, 2)
	ctx := t.Context()
	cl := take(t, q, "deploy", 1, id)
	old1, old2 := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cid1, cid2 := strings.Repeat("c", 64), strings.Repeat("d", 64)
	execQueue(t, q, `UPDATE tasks SET result=json_object('mutation_started',json('true'),'run_id',1,'stack_replica_intent',json_object('members',json_array(json_object('replica','1','previous_container_id',?),json_object('replica','2','previous_container_id',?)))),payload=json_set(payload,'$.stack_submission',json('{}')) WHERE id=?`, old1, old2, id)
	record := func(slot int, cid string, want bool) {
		t.Helper()
		e := q.transaction(ctx, func(tx *sql.Tx) error { return q.recordStackCandidate(ctx, tx, *cl, 1, slot, cid) })
		if (e == nil) != want {
			t.Fatalf("slot %d saved=%t, want %t: %v", slot, e == nil, want, e)
		}
	}
	record(2, cid2, false)
	record(1, old2, false)
	record(1, cid1, true)
	record(1, cid1, false)
	record(2, cid1, false)
	execQueue(t, q, `CREATE TRIGGER abort_receipt BEFORE UPDATE ON tasks BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	record(2, cid2, false)
	eqQuery(t, q, "1:"+cid1, `SELECT json_array_length(payload,'$.stack_submission.candidate_ids')||':'||json_extract(payload,'$.stack_submission.candidate_ids[0]') FROM tasks WHERE id=?`, id)
	execQueue(t, q, `DROP TRIGGER abort_receipt`)
	record(2, cid2, true)
	record(3, strings.Repeat("e", 64), false)
	eqQuery(t, q, cid1+":"+cid2, `SELECT json_extract(payload,'$.stack_submission.candidate_ids[0]')||':'||json_extract(payload,'$.stack_submission.candidate_ids[1]') FROM tasks WHERE id=?`, id)
}
func TestOwnedPortainerQueueApproval(t *testing.T) { ownedStackTask(t, false) }
func TestOwnedPortainerQueueSubmit(t *testing.T)   { ownedStackTask(t, true) }
func ownedStackTask(t *testing.T, full bool) {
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
		Base, Key, Digest, ReplicaTag string
		Endpoint, Stack               int64
		Targets                       []fields
	}
	if json.Unmarshal(b, &v) != nil {
		t.Fatal("invalid fixture")
	}
	u, e := url.Parse(v.Base)
	if e != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Scheme != "http" {
		t.Fatal("invalid fixture endpoint")
	}
	digest := ""
	if full || v.ReplicaTag != "" {
		digest = v.Digest
		if digest == "" {
			t.Fatal("fixture digest missing")
		}
	}
	tag := "3.21"
	if v.ReplicaTag != "" {
		tag = v.ReplicaTag
	}
	lost := os.Getenv("RT_STACK_REPLICA_LOST_ACK") == "1" && v.ReplicaTag != ""
	var creates, stops atomic.Int32
	if lost {
		proxy := httputil.NewSingleHostReverseProxy(u)
		proxy.ModifyResponse = func(r *http.Response) error {
			if r.Request.Method == "POST" && strings.HasSuffix(r.Request.URL.Path, "/containers/create") && r.StatusCode == 201 {
				creates.Add(1)
				_ = r.Body.Close()
				panic(http.ErrAbortHandler)
			}
			if strings.HasSuffix(r.Request.URL.Path, "/stop") {
				stops.Add(1)
			}
			return nil
		}
		srv := httptest.NewServer(proxy)
		defer srv.Close()
		v.Base = srv.URL
	}
	q, token, id := stackTaskFixture(t, v.Base, v.Key, v.Endpoint, v.Stack, digest, tag, full)
	if v.Targets != nil {
		verifyRuntimeTargetHTTP(t, q, token, v.Targets)
	}
	clients := pool.New(q, rt.NewPortainer)
	defer func() {
		if err := clients.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	read := func(ctx context.Context, executor, task int64) (deployplan.Evidence, error) {
		return q.ReviewStackDeploymentTask(ctx, executor, task, rt.StackAdmissionReader(clients, executor))
	}
	ctx := t.Context()
	cl := take(t, q, "deploy", 1, id)
	ev, e := read(ctx, 1, id)
	if e != nil {
		t.Fatal("read actual stack", e)
	}
	b, e = json.Marshal(ev.ConfigurationDiff)
	if v.ReplicaTag == "" && (e != nil || !strings.Contains(string(b), "/compose/services/api/image") || strings.Contains(string(b), "/worker/")) {
		t.Fatal("expected only api image to change; worker already has the target digest")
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
	if v.ReplicaTag != "" {
		var path, intent string
		if e = q.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); e != nil {
			t.Fatal(e)
		}
		if e = q.db.QueryRow(`SELECT json_extract(result,'$.stack_replica_intent') FROM tasks WHERE id=? AND json_type(result,'$.mutation_started')='false'`, id).Scan(&intent); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, "intent.json"), []byte(intent), 0600); e != nil {
			t.Fatal(e)
		}
		multi := os.Getenv("RT_STACK_MULTI_REPLICA_PROBE") == "1"
		failSecond := multi && os.Getenv("RT_STACK_MULTI_RECEIPT_FAIL") == "1"
		if multi {
			var got struct {
				Members []struct {
					Slot string `json:"replica"`
					ID   string `json:"previous_container_id"`
				}
				Service string
			}
			if e = json.Unmarshal([]byte(intent), &got); e != nil || got.Service != "api" || len(got.Members) != 2 || got.Members[0].Slot != "1" || got.Members[1].Slot != "2" || got.Members[0].ID == got.Members[1].ID {
				t.Fatal("invalid reviewed replica set", e)
			}
			if failSecond {
				execQueue(t, q, `CREATE TRIGGER abort_second BEFORE UPDATE OF payload ON tasks WHEN json_array_length(NEW.payload,'$.stack_submission.candidate_ids')=2 BEGIN SELECT RAISE(ABORT,'second receipt'); END`)
			}
		}
		var owner map[string]string
		if e = q.transaction(ctx, func(tx *sql.Tx) (err error) { owner, err = stackOwner(ctx, tx, id); return }); e != nil {
			t.Fatal(e)
		}
		ownerBytes, _ := json.Marshal(owner)
		if e = os.WriteFile(filepath.Join(dir, "owner.json"), ownerBytes, 0600); e != nil {
			t.Fatal(e)
		}
		w, e := q.SubmitStackReplica(ctx, *cl, run, rt.SubmitStackReplica)
		if lost {
			if e != rt.ErrSubmissionUnknown || w.task != id || creates.Load() != 1 || stops.Load() != 0 {
				t.Fatal("lost create reply did not stop at candidate", e)
			}
			if e = q.HandoffReadiness(ctx, w, Submission{}); e == nil {
				t.Fatal("ambiguous create handed off")
			}
			if _, e = q.SubmitStackReplica(ctx, *cl, run, rt.SubmitStackReplica); e == nil {
				t.Fatal("replayed candidate creation")
			}
			if ok, e := q.Finish(ctx, *cl, Completion{State: "needs_attention"}); e != nil || !ok {
				t.Fatal(e)
			}
			eqQuery(t, q, "needs_attention:1:1:1", `SELECT state||':'||attempts||':'||(json_type(payload,'$.stack_submission.candidate_id') IS NULL)||':'||(json_extract(result,'$.snapshot_id')>0) FROM tasks WHERE id=?`, id)
			return
		}
		if failSecond {
			if e == nil || w.task != id || q.HandoffReadiness(ctx, w, Submission{}) == nil {
				t.Fatal("partial write accepted", e)
			}
			eqQuery(t, q, "1", `SELECT json_array_length(payload,'$.stack_submission.candidate_ids') FROM tasks WHERE id=?`, id)
		} else {
			if e != nil {
				t.Fatal("scoped submit", e)
			}
			if _, e = q.SubmitStackReplica(ctx, *cl, run, rt.SubmitStackReplica); e == nil {
				t.Fatal("replayed write")
			}
			if e = q.HandoffReadiness(ctx, w, Submission{}); e != nil {
				t.Fatal(e)
			}
			if !multi {
				var cid string
				if e = q.db.QueryRow(`SELECT json_extract(payload,'$.stack_submission.candidate_id') FROM tasks WHERE id=?`, id).Scan(&cid); e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(filepath.Join(dir, "candidate-id"), []byte(cid), 0600); e != nil {
					t.Fatal(e)
				}
			}
		}
		execQueue(t, q, `VACUUM INTO ?`, filepath.Join(dir, "releases.db"))
		secret, e := os.ReadFile(filepath.Join(filepath.Dir(path), "system-secrets.json"))
		if e != nil || os.WriteFile(filepath.Join(dir, "system-secrets.json"), secret, 0600) != nil {
			t.Fatal("copy disposable keys")
		}
		if e = os.WriteFile(filepath.Join(dir, "review-session"), []byte(token), 0600); e != nil {
			t.Fatal(e)
		}
		return
	}
	if full {
		w, e := q.SubmitStackDeployment(ctx, *cl, run, rt.SubmitStackDeployment)
		if e != nil || w.task != id {
			t.Fatal("Stack queue submit", e)
		}
		eqQuery(t, q, "1", `SELECT count(*) FROM tasks t JOIN executor_snapshots s ON s.id=json_extract(t.result,'$.snapshot_id') WHERE t.id=? AND s.executor_run_id=? AND s.trigger='pre_update' AND json_extract(s.snapshot_data,'$.kind')='executor_encrypted_v1' AND json_type(t.result,'$.mutation_started')='true' AND t.state='running'`, id, run)
		if _, e = q.SubmitStackDeployment(ctx, *cl, run, rt.SubmitStackDeployment); e == nil {
			t.Fatal("replayed submission")
		}
		var installation, target string
		if e = q.db.QueryRow(`SELECT i.installation_id,p.target_id FROM managed_deployment_identity i JOIN deployment_plans p ON p.task_id=? WHERE i.singleton=1 AND p.state='approved'`, id).Scan(&installation, &target); e != nil {
			t.Fatal(e)
		}
		expected, _ := json.Marshal(fields{"releasetracker.io/managed-by": installation, "releasetracker.io/target-id": target, "releasetracker.io/schema": "1", "releasetracker.io/deployment-id": fmt.Sprint(id)})
		if e = os.WriteFile(filepath.Join(dir, "stack-owner.json"), expected, 0600); e != nil {
			t.Fatal(e)
		}
		var baseline string
		if e = q.db.QueryRow(`SELECT json_extract(payload,'$.readiness_baseline') FROM tasks WHERE id=?`, id).Scan(&baseline); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, "stack-baseline.json"), []byte(baseline), 0600); e != nil {
			t.Fatal(e)
		}
		if e = q.HandoffReadiness(ctx, w, Submission{}); e != nil {
			t.Fatal("handoff", e)
		}
		var path string
		if e = q.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); e != nil {
			t.Fatal(e)
		}
		if e = q.Close(); e != nil {
			t.Fatal(e)
		}
		observer, e := OpenQueue(ctx, filepath.Dir(path))
		if e != nil {
			t.Fatal(e)
		}
		defer observer.Close()
		for range 120 {
			if _, e = observer.ObserveReadiness(ctx, observer.StackDeploymentReadiness(rt.ReadStackNativeState)); e != nil {
				t.Fatal(e)
			}
			if ok, e := observer.FinalizeReadiness(ctx); e != nil {
				t.Fatal(e)
			} else if ok {
				break
			}
			time.Sleep(time.Second)
		}
		eqQuery(t, observer, "succeeded:1:healthy", `SELECT state||':'||attempts||':'||json_extract(result,'$.health_check.outcome') FROM tasks WHERE id=?`, id)
		eqQuery(t, observer, "2", `SELECT count(*) FROM deployment_observations o,json_each(o.verification,'$.target.containers') g WHERE o.task_id=? AND json_extract(g.value,'$[0].id')<>json_extract(o.verification,'$.baseline.containers.'||g.key||'[0].id')`, id)
		queueStackRollback(t, observer, token, filepath.Dir(path), dir)
		return
	}
	if _, e = q.SubmitStackDeployment(ctx, *cl, run, rt.SubmitStackDeployment); e != rt.ErrUnselectedStackPull {
		t.Fatal("partial deployment reached submit", e)
	}
	if _, e = q.CheckpointDeploymentWrite(ctx, *cl, run, fresh, json.RawMessage(`{"fixture":true}`)); e != errWriteBlocked {
		t.Fatal("partial Stack reached write checkpoint", e)
	}
	eqQuery(t, q, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, id)
	t.Log("approved one selected service; the queue refused a whole-Stack write before recording a mutation")
}
