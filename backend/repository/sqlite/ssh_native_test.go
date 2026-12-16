package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
	"github.com/dalamudx/ReleaseTracker/backend/internal/worker"
	fetch "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"github.com/fernet/fernet-go"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type nativeSSHCase struct{ Strategy, Action, Directory, Project string }

type nativeSSHAccess struct {
	Port                            int
	Pin, Password, Old, New, Digest string
	Cases                           []nativeSSHCase
}

func readNativeSSHAccess(t *testing.T, subdir string, cases int) nativeSSHAccess {
	t.Helper()
	dir := os.Getenv("RT_SSH_NATIVE_DIR")
	if dir == "" {
		t.Skip("set RT_SSH_NATIVE_DIR to run native SSH fixture test")
	}
	if filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") {
		t.Fatal("invalid fixture directory")
	}
	var access nativeSSHAccess
	b, e := os.ReadFile(filepath.Join(dir, subdir, "native.json"))
	if e != nil || json.Unmarshal(b, &access) != nil {
		t.Fatal("missing fixture access")
	}
	if access.Old != "docker.m.daocloud.io/library/alpine:3.20" || access.New != "docker.m.daocloud.io/library/alpine:3.21" || !imageSHA256.MatchString(access.Digest) || len(access.Cases) != cases {
		t.Fatal("unexpected fixture images")
	}
	return access
}

// The registry response is synthetic; owner, task evidence, approval and run are real.
func prepareNativeSSH(t *testing.T, q *Queue, access nativeSSHAccess, c nativeSSHCase, id int64, token string) (*Claim, int64, fields) {
	t.Helper()
	ctx := t.Context()
	name := c.Strategy
	if c.Action != "" {
		if c.Action != "restore_files" && c.Action != "verify_and_unlock" {
			t.Fatal("unexpected recovery action")
		}
		name += "-" + c.Action
	}
	if (c.Strategy != "source" && c.Strategy != "override") || c.Directory != "/owned-"+name || c.Project != "rt-"+name {
		t.Fatal("invalid fixture project")
	}
	secret, e := fernet.EncryptAndSign([]byte(access.Password), q.key)
	if e != nil {
		t.Fatal(e)
	}
	secrets, _ := json.Marshal(fields{"auth_method": "password", "password": string(secret)})
	cfg, _ := json.Marshal(fields{"host": "127.0.0.1", "port": access.Port, "username": "fixture", "host_key": access.Pin})
	credentialID := 98 + id
	execQueue(t, q, `INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(?,?,'ssh','',?,'2026-01-01','2026-01-01')`, credentialID, c.Project, string(secrets))
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,enabled,config,credential_id,created_at,updated_at) VALUES(?,?,'ssh',1,?,?,'2026-01-01','2026-01-01')`, id, c.Project, string(cfg), credentialID)
	if id == 1 {
		execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'fixture','2026-01-01','2026-01-01');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_type,source_key,source_config,created_at,updated_at) VALUES(10,71,'container','image','{"registry":"docker.m.daocloud.io","image":"library/alpine","release_channels":[{"release_channel_key":"stable","name":"stable","type":"release"}]}','2026-01-01','2026-01-01')`)
		wire := discoveryTransport(func(r *http.Request) (*http.Response, error) {
			body := ""
			h := http.Header{}
			switch r.Method + " " + r.URL.Path {
			case "GET /v2/library/alpine/tags/list":
				body = `{"tags":["3.21"]}`
			case "HEAD /v2/library/alpine/manifests/3.21":
				h.Set("Docker-Content-Digest", access.Digest)
			default:
				return nil, errors.New("unexpected fixture registry query")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: h}, nil
		})
		fetchID, e := q.EnqueueFetch(ctx, FetchRequest{Tracker: "fixture", Mode: "manual"}, time.Now())
		if e != nil {
			t.Fatal(e)
		}
		fc := take(t, q, "fetch", 1, fetchID)
		if e = worker.FetchHandler(q, fetch.Execute(q, source.ReleaseReader(wire)))(ctx, *fc); e != nil {
			t.Fatal(e)
		}
	}
	ref := fields{"mode": "ssh_compose", "project": c.Project, "working_dir": c.Directory, "config_files": []any{"compose.yml"}, "tool": "docker_compose", "write_strategy": c.Strategy}
	refJSON, _ := json.Marshal(ref)
	execQueue(t, q, `INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,image_reference_mode,target_ref,health_check,created_at,updated_at) VALUES(?,?,'ssh',?,'fixture',1,'immediate','tag',?,'{"readiness_enabled":true,"use_system_readiness_defaults":false,"readiness_timeout_seconds":60,"readiness_interval_seconds":1,"readiness_stable_seconds":1}','2026-01-01','2026-01-01')`, id, c.Project, id, string(refJSON))
	execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(?,'b',10,'stable','2026-01-01','2026-01-01')`, id)
	if c.Strategy == "override" {
		window, _ := json.Marshal(fields{"timezone": "UTC", "start_time": "23:00", "end_time": "02:00", "days_of_week": []int{int(time.Now().UTC().Weekday()) % 7}})
		// Python weekdays start at Monday; this permits tomorrow, not the manual request's day.
		execQueue(t, q, `UPDATE executors SET update_mode='maintenance_window',maintenance_window=? WHERE id=?`, string(window), id)
	} else {
		execQueue(t, q, `UPDATE executors SET update_mode='manual' WHERE id=?`, id)
	}
	material, e := q.RuntimeMaterial(ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	owner, e := sshruntime.ReadProjectOwner(ctx, material, nil, ref)
	if e != nil {
		t.Fatal("owner", e)
	}
	execQueue(t, q, `INSERT INTO ssh_compose_ownership(executor_id,runtime_key,project,working_dir) VALUES(?,?,?,?)`, id, owner.RuntimeKey, owner.Project, owner.Directory)
	reads := 0
	read := func(ctx context.Context, executor, task int64) (deployplan.Evidence, error) {
		reads++
		return q.ReviewSSHDeploymentTask(ctx, executor, task, sshruntime.ReadOwnedAdmission)
	}
	routes := gin.New()
	controller.RegisterExecutorRuns(routes, q)
	controller.RegisterDeploymentPlans(routes, q, read)
	controller.RegisterDeploymentApproval(routes, q, read)
	request := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		routes.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("native administrator request: %d %s", res.Code, res.Body.String())
		}
		return res
	}
	runPath := fmt.Sprintf("/api/executors/%d/run", id)
	queued := request("POST", runPath, "", 202)
	var receipt struct {
		ID int64 `json:"task_id"`
	}
	if e = json.Unmarshal(queued.Body.Bytes(), &receipt); e != nil || receipt.ID == 0 {
		t.Fatal("manual receipt", e)
	}
	if repeated := request("POST", runPath, "", 202); repeated.Body.String() != queued.Body.String() {
		t.Fatal("manual run not reused")
	}
	cid := receipt.ID
	var raw, scope string
	if e = q.db.QueryRow(`SELECT payload,resource_key FROM tasks WHERE id=?`, cid).Scan(&raw, &scope); e != nil {
		t.Fatal(e)
	}
	p, e := materialJSON(&raw)
	if e != nil {
		t.Fatal(e)
	}
	ev, e := q.ReviewSSHDeploymentTask(ctx, id, cid, sshruntime.ReadOwnedAdmission)
	if e != nil {
		t.Fatal("review", e)
	}
	initial := take(t, q, "deploy", 3, cid)
	plan, e := q.StageDeployment(ctx, *initial, ev)
	if e != nil || plan == nil || plan.State != "pending" || ev.ConfigurationDiff == nil {
		t.Fatal("stage native review", plan, e)
	}
	res := request("GET", fmt.Sprintf("/api/tasks/%d/deployment-plan?refresh=true", cid), "", 200)
	var refreshed deployplan.Plan
	if e = json.Unmarshal(res.Body.Bytes(), &refreshed); e != nil || refreshed.Fingerprint != plan.Fingerprint || refreshed.ID != plan.ID {
		t.Fatal("native refreshed review changed", e)
	}
	path := fmt.Sprintf("/api/tasks/%d/approve", cid)
	request("POST", path, fmt.Sprintf(`{"plan_id":%d,"fingerprint":"old","plan_reviewed":true}`, plan.ID), 409)
	eqQuery(t, q, "queued:1:0", `SELECT state||':'||approval_pending||':'||attempts FROM tasks WHERE id=?`, cid)
	body := fmt.Sprintf(`{"plan_id":%d,"fingerprint":%q,"plan_reviewed":true}`, plan.ID, plan.Fingerprint)
	request("POST", path, body, 202)
	request("POST", path, body, 202)
	if reads != 2 {
		t.Fatal("unexpected native evidence reads", reads)
	}
	eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, cid)
	claim, e := q.Claim(ctx, "deploy", 3*time.Minute, 3)
	if e != nil || claim == nil || claim.ID != cid || claim.ResourceKey != scope || scope != "deployment-mutations:engine:"+owner.RuntimeKey {
		t.Fatal("approved claim must match observed engine", e)
	}
	if n, e := q.StartAttempt(ctx, *claim); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	run, e := q.PrepareDeploymentRun(ctx, *claim, ev)
	if e != nil {
		t.Fatal(e)
	}
	return claim, run, p
}

func TestIsolatedSSHTwoEngineDeployment(t *testing.T) {
	first := readNativeSSHAccess(t, "source", 1)
	second := readNativeSSHAccess(t, "override", 1)
	if first.Port == second.Port || first.Digest != second.Digest {
		t.Fatal("unexpected pair of fixture engines")
	}
	q, dir := newTestQueue(t)
	peer, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	token := fixtureApprover(t, q)
	c1, r1, _ := prepareNativeSSH(t, q, first, first.Cases[0], 1, token)
	c2, r2, _ := prepareNativeSSH(t, peer, second, second.Cases[0], 2, token)
	if c1.ResourceKey == c2.ResourceKey {
		t.Fatal("distinct engines share a mutation scope")
	}
	t.Run("writes", func(t *testing.T) {
		for _, w := range []struct {
			q      *Queue
			c      *Claim
			run    int64
			access nativeSSHAccess
		}{{q, c1, r1, first}, {peer, c2, r2, second}} {
			t.Run(w.access.Cases[0].Project, func(t *testing.T) {
				t.Parallel()
				written, result, e := w.q.SubmitSSHDeployment(t.Context(), *w.c, w.run, sshruntime.ApplyOwnedDeployment)
				if e != nil || result.Skipped {
					t.Fatal("submit", e, result.Skipped)
				}
				from, to := "3.20", "3.21"
				diagnostics := fields{"services": []any{fields{"service": "b", "status": "updated", "from_version": w.access.Old, "to_version": w.access.New}}, "readiness_context": result.ReadinessContext}
				if e = w.q.HandoffReadiness(t.Context(), written, Submission{FromVersion: &from, ToVersion: &to, Diagnostics: diagnostics}); e != nil {
					t.Fatal(e)
				}
				eqQuery(t, w.q, strings.TrimPrefix(w.c.ResourceKey, "deployment-mutations:"), `SELECT resource_scope FROM deployment_observations WHERE task_id=?`, w.c.ID)
			})
		}
	})
}
func TestIsolatedSSHNativeDeployment(t *testing.T) {
	access := readNativeSSHAccess(t, "", 4)
	for _, c := range access.Cases {
		t.Run(c.Project, func(t *testing.T) {
			ctx := t.Context()
			q, dbDir := newTestQueue(t)
			claim, run, p := prepareNativeSSH(t, q, access, c, 1, fixtureApprover(t, q))
			cid, scope := claim.ID, claim.ResourceKey
			written, result, e := q.SubmitSSHDeployment(ctx, *claim, run, sshruntime.ApplyOwnedDeployment)
			if c.Action == "" {
				if e != nil || result.Skipped {
					t.Fatal("submit", result.Skipped, e)
				}
				from, to := "3.20", "3.21"
				diagnostics := fields{"services": []any{fields{"service": "b", "status": "updated", "from_version": access.Old, "to_version": access.New}}, "readiness_context": result.ReadinessContext}
				if e = q.HandoffReadiness(ctx, written, Submission{FromVersion: &from, ToVersion: &to, Diagnostics: diagnostics}); e != nil {
					t.Fatal("handoff", e)
				}
				eqQuery(t, q, strings.TrimPrefix(scope, "deployment-mutations:"), `SELECT resource_scope FROM deployment_observations WHERE task_id=?`, cid)
			} else if e == nil {
				t.Fatal("missing remote acknowledgement accepted")
			}
			if e = q.Close(); e != nil {
				t.Fatal(e)
			}
			q, e = OpenQueue(ctx, dbDir)
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			if _, e = q.RecoverExpired(ctx, true); e != nil {
				t.Fatal(e)
			}
			if replay, e := q.Claim(ctx, "deploy", time.Minute, 1); e != nil || replay != nil {
				t.Fatal("deployment replay", e)
			}
			if c.Action != "" {
				eqQuery(t, q, "needs_attention", `SELECT state FROM tasks WHERE id=?`, cid)
				eqQuery(t, q, "1", `SELECT count(*) FROM task_attempts WHERE task_id=?`, cid)
				var snapshot int64
				if e = q.db.QueryRow(`SELECT id FROM executor_snapshots WHERE executor_run_id=? AND locked=1`, run).Scan(&snapshot); e != nil {
					t.Fatal(e)
				}
				enqueueRecovery := func(action string) int64 {
					body, _ := json.Marshal(fields{"executor_id": 1, "snapshot_id": snapshot, "action": action, "config_identity": p["config_identity"]})
					id, e := q.Enqueue(ctx, EnqueueRequest{Kind: "recover", ResourceKey: scope, DedupeKey: "native-" + action, TriggerMode: "manual", Payload: body}, time.Now())
					if e != nil {
						t.Fatal(e)
					}
					return id
				}
				rid := enqueueRecovery(c.Action)
				rc := take(t, q, "recover", 1, rid)
				if e = q.ExecuteClaimedSSHRecovery(ctx, *rc, sshruntime.ApplyOwnedRecovery); e != nil {
					t.Fatal("recover", e)
				}
				eqQuery(t, q, "succeeded", `SELECT state FROM tasks WHERE id=?`, rid)
				eqQuery(t, q, "0", `SELECT json_extract(result,'$.containers_restored') FROM tasks WHERE id=?`, rid)
				if c.Action == "restore_files" {
					eqQuery(t, q, "1", `SELECT locked FROM executor_snapshots WHERE id=?`, snapshot)
					verify := enqueueRecovery("verify_and_unlock")
					if _, e = q.PreviewSSHRecoveryTask(ctx, verify, sshruntime.ReviewOwnedRecovery); e == nil {
						t.Fatal("restored files falsely proved container rollback")
					}
					eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, verify)
				} else {
					eqQuery(t, q, "0", `SELECT locked FROM executor_snapshots WHERE id=?`, snapshot)
					eqQuery(t, q, "failed:operator_reconciled", `SELECT state||':'||error_code FROM tasks WHERE id=?`, cid)
				}
				t.Log("lost SSH acknowledgement retained snapshot; explicit native recovery completed without deployment replay or claiming container restoration")
				return
			}
			deadline := time.Now().Add(90 * time.Second)
			settled := false
			for time.Now().Before(deadline) {
				if _, e = q.ObserveReadiness(ctx, q.SSHDeploymentReadiness(sshruntime.ReadOwnedNativeState)); e != nil {
					t.Fatal("observe", e)
				}
				if settled, e = q.FinalizeReadiness(ctx); e != nil {
					t.Fatal("finalize", e)
				}
				if settled {
					break
				}
				time.Sleep(time.Second)
			}
			if !settled {
				t.Fatal("native readiness did not settle")
			}
			eqQuery(t, q, "succeeded", `SELECT state FROM tasks WHERE id=?`, cid)
			eqQuery(t, q, "0", `SELECT locked FROM executor_snapshots WHERE executor_run_id=?`, run)
			eqQuery(t, q, "success:healthy", `SELECT final_result FROM executor_notification_intents WHERE run_id=?`, run)
			eqQuery(t, q, "1", `SELECT count(*) FROM task_attempts WHERE task_id=?`, cid)
			execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.runtime_health_interval_seconds','300','now')`)
			if saved, err := q.CheckRuntimeHealth(ctx, cid, q.SSHDeploymentReadiness(sshruntime.ReadOwnedNativeState)); err != nil || !saved {
				t.Fatal("monitor completed native deployment", saved, err)
			}
			eqQuery(t, q, "healthy:0", `SELECT json_extract(value,'$.outcome')||':'||json_extract(value,'$.failures') FROM settings WHERE key='runtime_health.'||?`, 1)
			eqQuery(t, q, "succeeded:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, cid)
			t.Log("native SSH task settled after reopen; only B selected; one deployment attempt")
		})
	}
}
