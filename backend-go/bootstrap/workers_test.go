package bootstrap

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/worker"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"github.com/fernet/fernet-go"
	_ "modernc.org/sqlite"
)

func initWorkerTestDB(t *testing.T, dir string) {
	t.Helper()
	migDir := filepath.Join("..", "..", "backend", "dbmate", "migrations")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE schema_migrations(version VARCHAR(128) PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(migDir, name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		upIdx := strings.Index(text, "-- migrate:up")
		if upIdx < 0 {
			continue
		}
		up := text[upIdx:]
		if nl := strings.IndexByte(up, '\n'); nl >= 0 {
			up = up[nl+1:]
		}
		if downIdx := strings.Index(up, "-- migrate:down"); downIdx >= 0 {
			up = up[:downIdx]
		}
		if _, err := db.Exec(up); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
		ver, _, _ := strings.Cut(name, "_")
		if _, err := db.Exec("INSERT INTO schema_migrations(version) VALUES(?)", ver); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWave3SchedulerHostPauseResumeDrainAndStop(t *testing.T) {
	dir := t.TempDir()
	initWorkerTestDB(t, dir)
	if err := sqlite.EnsureFreshSystemSecrets(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	harness := &liveRuntimeHarness{dir: dir, now: time.Now}
	if err := harness.StartRuntime(t.Context()); err != nil {
		t.Fatalf("StartRuntime: %v", err)
	}
	harness.PauseScheduler()
	harness.ResumeScheduler()
	if harness.HasActiveWork(true) {
		t.Fatal("expected no active mutation work on fresh DB")
	}
	drainCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := harness.DrainBackground(drainCtx); err != nil {
		t.Fatalf("DrainBackground: %v", err)
	}
	stopCtx, stopCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopCancel()
	if err := harness.StopRuntime(stopCtx); err != nil {
		t.Fatalf("StopRuntime: %v", err)
	}
}

func TestWorkerHostResumeRestartsDrainedWorkers(t *testing.T) {
	dir := t.TempDir()
	initWorkerTestDB(t, dir)
	if err := sqlite.EnsureFreshSystemSecrets(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	harness := &liveRuntimeHarness{dir: dir, now: time.Now}
	if err := harness.StartRuntime(t.Context()); err != nil {
		t.Fatalf("StartRuntime: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = harness.StopRuntime(stopCtx)
	}()
	harness.PauseScheduler()
	drainCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := harness.DrainBackground(drainCtx); err != nil {
		t.Fatalf("DrainBackground: %v", err)
	}
	if harness.workers.IsStarted() {
		t.Fatal("expected workerHost stopped after DrainBackground")
	}
	// Simulates OnlineRestore rolling back after DrainBackground without calling StopRuntime.
	harness.ResumeScheduler()
	if !harness.workers.IsStarted() {
		t.Fatal("expected ResumeScheduler to restart drained workerHost")
	}
}

func TestWorkerHostDeployTaskEndToEndKubernetes(t *testing.T) {
	const oldImg = "registry.example.test/library/nginx:1.26@sha256:0000000000000000000000000000000000000000000000000000000000000000"
	const newImg = "registry.example.test/library/nginx:1.27"
	const newDig = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	var patchCalls atomic.Int32
	var patchedImage atomic.Value
	var curGen atomic.Int64
	curGen.Store(1)
	var curImg atomic.Value
	curImg.Store(oldImg)

	kubeSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/apps/v1/namespaces/default/deployments/web" {
			http.NotFound(w, r)
			return
		}
		img := curImg.Load().(string)
		gen := curGen.Load()
		if r.Method == http.MethodPatch {
			body, _ := io.ReadAll(r.Body)
			var patch map[string]any
			_ = json.Unmarshal(body, &patch)
			spec, _ := patch["spec"].(map[string]any)
			tpl, _ := spec["template"].(map[string]any)
			tSpec, _ := tpl["spec"].(map[string]any)
			ctrs, _ := tSpec["containers"].([]any)
			var nextAnns map[string]any
			if tm, ok := tpl["metadata"].(map[string]any); ok {
				nextAnns, _ = tm["annotations"].(map[string]any)
			}
			if len(ctrs) == 1 {
				if c0, ok := ctrs[0].(map[string]any); ok {
					if s, _ := c0["image"].(string); s != "" {
						img = s
						curImg.Store(img)
						patchedImage.Store(img)
					}
				}
			}
			gen = curGen.Add(1)
			patchCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "apps/v1",
				"kind":       "Deployment",
				"metadata":   map[string]any{"name": "web", "namespace": "default", "uid": "uid-web-1", "resourceVersion": "rv-" + strings.Repeat("2", int(gen)), "generation": gen},
				"spec": map[string]any{
					"replicas": 1,
					"template": map[string]any{
						"metadata": map[string]any{"annotations": nextAnns},
						"spec":     map[string]any{"containers": []any{map[string]any{"name": "web", "image": img, "imagePullPolicy": "IfNotPresent"}}},
					},
				},
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata":   map[string]any{"name": "web", "namespace": "default", "uid": "uid-web-1", "resourceVersion": "rv-1", "generation": gen},
			"spec": map[string]any{
				"replicas": 1,
				"template": map[string]any{
					"metadata": map[string]any{},
					"spec":     map[string]any{"containers": []any{map[string]any{"name": "web", "image": img, "imagePullPolicy": "IfNotPresent"}}},
				},
			},
		})
	}))
	defer kubeSrv.Close()

	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: kubeSrv.Certificate().Raw}))
	dir := t.TempDir()
	initWorkerTestDB(t, dir)
	if err := sqlite.EnsureFreshSystemSecrets(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	secRaw, err := os.ReadFile(filepath.Join(dir, "system-secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	var secObj map[string]string
	_ = json.Unmarshal(secRaw, &secObj)
	fk, err := fernet.DecodeKey(secObj["encryption_key"])
	if err != nil {
		t.Fatal(err)
	}
	kubeCfgObj := map[string]any{
		"apiVersion": "v1",
		"kind":       "Config",
		"current-context": "test",
		"clusters": []any{map[string]any{"name": "test", "cluster": map[string]any{"server": kubeSrv.URL, "certificate-authority-data": base64.StdEncoding.EncodeToString([]byte(caPEM))}}},
		"contexts": []any{map[string]any{"name": "test", "context": map[string]any{"cluster": "test", "user": "test"}}},
		"users":    []any{map[string]any{"name": "test", "user": map[string]any{"token": "fake-bearer"}}},
	}
	kubeCfgBytes, _ := json.Marshal(kubeCfgObj)
	encKube, err := fernet.EncryptAndSign(kubeCfgBytes, fk)
	if err != nil {
		t.Fatal(err)
	}
	secJSON, _ := json.Marshal(map[string]any{"kubeconfig": string(encKube)})
	cfgJSON, _ := json.Marshal(map[string]any{"namespace": "default"})
	refJSON, _ := json.Marshal(map[string]any{"mode": "kubernetes_workload", "namespace": "default", "kind": "Deployment", "name": "web", "services": []any{map[string]any{"service": "web", "image": oldImg}}, "service_count": 1})
	srcCfgJSON, _ := json.Marshal(map[string]any{
		"registry": "registry.example.test",
		"image":    "library/nginx",
		"release_channels": []any{map[string]any{"name": "stable", "release_channel_key": "stable", "type": "release", "enabled": true}},
	})

	rawDB, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	mustExec := func(qstr string, args ...any) {
		t.Helper()
		if _, e := rawDB.Exec(qstr, args...); e != nil {
			t.Fatalf("exec %s: %v", qstr, e)
		}
	}
	mustExec(`INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(1,'k8s','kubernetes_runtime','',?,'2026-01-01','2026-01-01')`, string(secJSON))
	mustExec(`INSERT INTO runtime_connections(id,name,type,enabled,config,credential_id,created_at,updated_at) VALUES(1,'local-k8s','kubernetes',1,?,1,'2026-01-01','2026-01-01')`, string(cfgJSON))
	mustExec(`INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(1,'nginx',1,'2026-01-01','2026-01-01')`)
	mustExec(`INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,enabled,source_config,created_at,updated_at) VALUES(10,1,'img','container',1,?,'2026-01-01','2026-01-01')`, string(srcCfgJSON))
	mustExec(`INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,health_check,created_at,updated_at) VALUES(1,'web-deploy','kubernetes',1,'nginx',1,'immediate',?,'{"readiness_enabled":true,"strategy":"auto","interval_seconds":1,"attempt_timeout_seconds":2,"probe_window_seconds":5}','2026-01-01','2026-01-01')`, string(refJSON))
	mustExec(`INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'web',10,'stable','2026-01-01','2026-01-01')`)
	rawDB.Close()

	harness := &liveRuntimeHarness{dir: dir, now: time.Now, disableWorkers: true}
	if err := harness.StartRuntime(t.Context()); err != nil {
		t.Fatalf("StartRuntime: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = harness.StopRuntime(stopCtx)
	}()
	q := harness.CurrentQueue()
	if _, err := q.EnqueueFetch(t.Context(), sqlite.FetchRequest{Tracker: "nginx", Mode: "manual"}, time.Now()); err != nil {
		t.Fatalf("EnqueueFetch: %v", err)
	}
	fcl, err := q.Claim(t.Context(), "fetch", time.Minute, 1)
	if err != nil || fcl == nil {
		t.Fatalf("Claim fetch: cl=%v err=%v", fcl, err)
	}
	reader := func(_ context.Context, _ fetch.Input) (fetch.Result, error) {
		dig := newDig
		ch := "stable"
		return fetch.Result{
			Batch: fetch.Batch{
				Listed: []string{"1.27"},
				Items: []selection.Candidate{{
					Release: discovery.Release{Tag: "1.27", Name: "1.27", Version: "1.27", Commit: &dig, URL: "https://registry.example.test"},
					Kind:    "container",
					Digest:  &dig,
					Channel: &ch,
				}},
			},
		}, nil
	}
	if err := worker.FetchHandler(q, fetch.Execute(q, reader))(t.Context(), *fcl); err != nil {
		t.Fatalf("FetchHandler: %v", err)
	}
	if _, err := q.DispatchDesired(t.Context(), time.Now()); err != nil {
		t.Fatalf("DispatchDesired: %v", err)
	}
	// First claim: StageDeployment must park unmanaged target for approval without patching.
	cl, err := q.Claim(t.Context(), "deploy", time.Minute, 1)
	if err != nil || cl == nil {
		t.Fatalf("Claim #1: cl=%v err=%v", cl, err)
	}
	if err := harness.workers.handleDeployTask(t.Context(), *cl); err != nil {
		t.Fatalf("handleDeployTask #1 (stage): %v", err)
	}
	if patchCalls.Load() != 0 {
		t.Fatalf("expected 0 patches while awaiting approval, got %d", patchCalls.Load())
	}

	// Approve the staged plan directly in SQLite (simulating admin approval) and reclaim.
	chkDB, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer chkDB.Close()
	var ap int
	var st, lastErr, res string
	var planID int64
	var fp string
	if err := chkDB.QueryRow(`SELECT state, approval_pending, COALESCE(error_code,''), COALESCE(result,'') FROM tasks WHERE id=?`, cl.ID).Scan(&st, &ap, &lastErr, &res); err != nil || ap != 1 {
		t.Fatalf("expected approval_pending=1 after stage, got state=%q ap=%d error_code=%q result=%s err=%v", st, ap, lastErr, res, err)
	}
	if err := chkDB.QueryRow(`SELECT id, fingerprint FROM deployment_plans WHERE task_id=? ORDER BY id DESC LIMIT 1`, cl.ID).Scan(&planID, &fp); err != nil || planID <= 0 {
		t.Fatalf("expected pending deployment plan, got id=%d err=%v", planID, err)
	}
	bootPw, err := q.EnsureAdminUser(t.Context())
	if err != nil || bootPw == "" {
		t.Fatalf("EnsureAdminUser: %v", err)
	}
	loginRes, err := q.Login(t.Context(), "admin", bootPw, nil, nil)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if _, err := q.ApproveDeploymentPlan(t.Context(), loginRes.Token.Access, cl.ID, taskmgmt.PlanApproval{PlanID: planID, Fingerprint: fp}, planEvidenceReader(q, harness.clients)); err != nil {
		t.Fatalf("ApproveDeploymentPlan: %v", err)
	}
	// Second claim: handleDeployTask must StartAttempt -> PrepareDeploymentRun -> SubmitKubeDeployment -> HandoffReadiness.
	cl2, err := q.Claim(t.Context(), "deploy", time.Minute, 1)
	if err != nil || cl2 == nil || cl2.ID != cl.ID {
		t.Fatalf("Claim #2: cl=%v err=%v", cl2, err)
	}
	if err := harness.workers.handleDeployTask(t.Context(), *cl2); err != nil {
		t.Fatalf("handleDeployTask #2 (execute): %v", err)
	}
	if patchCalls.Load() != 1 {
		var st2, errCode2, res2, planSt string
		_ = chkDB.QueryRow(`SELECT state, COALESCE(error_code,''), COALESCE(result,'') FROM tasks WHERE id=?`, cl.ID).Scan(&st2, &errCode2, &res2)
		_ = chkDB.QueryRow(`SELECT state FROM deployment_plans WHERE id=?`, planID).Scan(&planSt)
		t.Fatalf("expected exactly 1 Kubernetes PATCH, got %d (task state=%q error_code=%q result=%s plan_state=%q)", patchCalls.Load(), st2, errCode2, res2, planSt)
	}
	wantPatched := "registry.example.test/library/nginx@" + newDig
	if got, _ := patchedImage.Load().(string); got != wantPatched {
		t.Fatalf("expected patched image %q, got %q", wantPatched, got)
	}
	var obsState string
	var runID int64
	var mutStarted int
	if err := chkDB.QueryRow(`SELECT state FROM deployment_observations WHERE task_id=?`, cl.ID).Scan(&obsState); err != nil || obsState != "waiting" {
		t.Fatalf("expected waiting deployment_observation, got state=%q err=%v", obsState, err)
	}
	if err := chkDB.QueryRow(`SELECT COALESCE(json_extract(result,'$.run_id'),0), COALESCE(json_extract(result,'$.mutation_started'),0) FROM tasks WHERE id=?`, cl.ID).Scan(&runID, &mutStarted); err != nil || runID <= 0 || mutStarted != 1 {
		t.Fatalf("expected run_id>0 and mutation_started=1, got runID=%d mut=%d err=%v", runID, mutStarted, err)
	}
}

func TestSSHSubmissionFromResultAndFinishDeploymentRun(t *testing.T) {
	res := deployplan.SSHDeploymentResult{
		Plan: deployplan.Object{
			"services": []any{
				map[string]any{"service": "web", "current_image": "nginx:1.26", "target_image": "nginx:1.27"},
			},
		},
		ReadinessContext: deployplan.Object{"deferred": true, "expected": map[string]any{"web": "sha256:abc"}},
	}
	sub := sshSubmissionFromResult(res)
	if sub.FromVersion == nil || *sub.FromVersion != "nginx:1.26" || sub.ToVersion == nil || *sub.ToVersion != "nginx:1.27" {
		t.Fatalf("unexpected versions: from=%v to=%v", sub.FromVersion, sub.ToVersion)
	}
	if sub.Diagnostics["readiness_context"] == nil {
		t.Fatal("expected readiness_context preserved for SSH HandoffReadiness")
	}
	svcs, ok := sub.Diagnostics["services"].([]any)
	if !ok || len(svcs) != 1 {
		t.Fatalf("expected 1 service entry in diagnostics, got %#v", sub.Diagnostics["services"])
	}

	// Verify FinishDeploymentRun closes executor_run_history on no_change and respects mutation_started guard.
	dir := t.TempDir()
	initWorkerTestDB(t, dir)
	if err := sqlite.EnsureFreshSystemSecrets(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	q, err := sqlite.OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	rawDB, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	nowSec := float64(time.Now().Unix())
	_, err = rawDB.Exec(`INSERT INTO runtime_connections(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'ssh','ssh',1,'{}','2026-01-01','2026-01-01')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,health_check,created_at,updated_at) VALUES(1,'ssh-app','ssh',1,'demo',1,'immediate','{"mode":"ssh_compose"}','{}','2026-01-01','2026-01-01')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`INSERT INTO executor_run_history(id,executor_id,started_at,status,created_at) VALUES(10,1,'2026-01-01T00:00:00','queued','2026-01-01T00:00:00'),(11,1,'2026-01-01T00:00:00','running','2026-01-01T00:00:00')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`INSERT INTO tasks(id,kind,state,dedupe_key,resource_key,payload,target_label,attempts,max_retries,due_at,created_at,updated_at,result) VALUES(100,'deploy','queued','d1','deployment-mutations:ssh1','{"executor_id":1}','ssh-app',0,1,?,?,?,'{"run_id":10,"mutation_started":false}'),(101,'deploy','queued','d2','deployment-mutations:ssh2','{"executor_id":1}','ssh-app',0,1,?,?,?,'{"run_id":11,"mutation_started":true}')`, nowSec, nowSec, nowSec, nowSec, nowSec, nowSec)
	if err != nil {
		t.Fatal(err)
	}
	c1, err := q.Claim(t.Context(), "deploy", time.Minute, 2)
	if err != nil || c1 == nil {
		t.Fatalf("claim c1: %v %v", c1, err)
	}
	if _, err := q.StartAttempt(t.Context(), *c1); err != nil {
		t.Fatal(err)
	}
	if err := q.FinishDeploymentRun(t.Context(), *c1, 10, "no_change", "", "already up to date"); err != nil {
		t.Fatalf("FinishDeploymentRun no_change: %v", err)
	}
	var tState, rStatus string
	var rFin sql.NullString
	if err := rawDB.QueryRow(`SELECT t.state, r.status, r.finished_at FROM tasks t JOIN executor_run_history r ON r.id=10 WHERE t.id=?`, c1.ID).Scan(&tState, &rStatus, &rFin); err != nil {
		t.Fatal(err)
	}
	if tState != "no_change" || rStatus != "skipped" || !rFin.Valid {
		t.Fatalf("expected no_change/skipped/finished, got %q/%q/%v", tState, rStatus, rFin)
	}
	c2, err := q.Claim(t.Context(), "deploy", time.Minute, 2)
	if err != nil || c2 == nil {
		t.Fatalf("claim c2: %v %v", c2, err)
	}
	if _, err := q.StartAttempt(t.Context(), *c2); err != nil {
		t.Fatal(err)
	}
	// mutation_started=true must reject non-needs_attention settlement and allow needs_attention.
	if err := q.FinishDeploymentRun(t.Context(), *c2, 11, "failed", "deploy_failed", ""); err == nil {
		t.Fatal("expected mutation_started=true to reject failed state")
	}
	if err := q.FinishDeploymentRun(t.Context(), *c2, 11, "needs_attention", "", "handoff failed"); err != nil {
		t.Fatalf("FinishDeploymentRun needs_attention: %v", err)
	}
	if err := rawDB.QueryRow(`SELECT t.state, r.status, r.finished_at FROM tasks t JOIN executor_run_history r ON r.id=11 WHERE t.id=?`, c2.ID).Scan(&tState, &rStatus, &rFin); err != nil {
		t.Fatal(err)
	}
	if tState != "needs_attention" || rStatus != "failed" || !rFin.Valid {
		t.Fatalf("expected needs_attention/failed/finished, got %q/%q/%v", tState, rStatus, rFin)
	}
}
