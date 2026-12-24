package bootstrap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/outboundhttp"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/worker"
	"github.com/dalamudx/ReleaseTracker/backend/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/notifications"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
	"github.com/fernet/fernet-go"
	_ "modernc.org/sqlite"
)

func InitTestDB(t *testing.T, dir string) {
	t.Helper()
	migDir := filepath.Join("..", "dbmate", "migrations")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE schema_migrations(version VARCHAR(128) PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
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

func seedRuntimeAdmin(t *testing.T, dir string) {
	t.Helper()
	if err := sqlite.EnsureFreshSystemSecrets(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	q, err := sqlite.OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if err := q.EnsureAdminUser(t.Context()); err != nil {
		t.Fatal(err)
	}
	const password = "runtime-test-password"
	if _, err := sqlite.ResetAdminPassword(t.Context(), dir, password); err != nil {
		t.Fatal(err)
	}
}

func TestSchedulerHostPauseResumeDrainAndStop(t *testing.T) {
	dir := t.TempDir()
	InitTestDB(t, dir)
	seedRuntimeAdmin(t, dir)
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
	InitTestDB(t, dir)
	seedRuntimeAdmin(t, dir)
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

func TestDeploymentFailureCode(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&source.HTTPFailure{Status: 302}, "upstream_http_302"},
		{outboundhttp.ErrDestination, "outbound_address_rejected"},
		{&source.HTTPFailure{Status: 403}, "upstream_http_403"},
		{fmt.Errorf("helm_chart_archive_digest_mismatch"), "helm_chart_digest_mismatch"},
		{fmt.Errorf("private signed URL"), "deploy_failed"},
	} {
		if got := deploymentFailureCode("helm_release", tc.err); got != tc.want {
			t.Fatal(got)
		}
	}
}

func TestWorkerErrorsAreBoundedAndRedacted(t *testing.T) {
	now := time.Now()
	var logs bytes.Buffer
	h := newWorkerHost(nil, nil, nil, notifications.Deliverer{}, slog.New(slog.NewJSONHandler(&logs, nil)), func() time.Time { return now })
	for range 2 {
		h.workerError("dispatch_desired", io.ErrUnexpectedEOF)
	}
	h.workerError("backup_options", context.Canceled)
	now = now.Add(time.Minute)
	h.workerError("dispatch_desired", io.ErrUnexpectedEOF)
	if strings.Count(logs.String(), "worker.failed") != 2 || strings.Contains(logs.String(), io.ErrUnexpectedEOF.Error()) {
		t.Fatal(logs.String())
	}
}

func TestWorkerHostDeployTaskEndToEndKubernetes(t *testing.T) {
	for _, tc := range []struct {
		name, mode, policy           string
		allowNever, disableReadiness bool
	}{
		{"digest", "digest", "", false, false},
		{"tag", "tag", "", false, false},
		{"same-tag", "tag", "IfNotPresent", false, false},
		{"same-tag-no-readiness", "tag", "IfNotPresent", false, true},
		{"same-tag-always", "tag", "Always", false, false},
		{"never-blocked", "tag", "Never", false, false},
		{"never-allowed", "tag", "Never", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) { exerciseKubeWorker(t, tc.mode, tc.policy, tc.allowNever, tc.disableReadiness) })
	}
}

func exerciseKubeWorker(t *testing.T, mode, policy string, allowNever, disableReadiness bool) {
	const platform = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	const manifest = `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + platform + `","platform":{"os":"linux","architecture":"amd64"}}]}`
	newDig := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest)))
	const nextDig = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	var registryUnavailable atomic.Bool
	registry := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if registryUnavailable.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/v2/":
			w.Header().Set("WWW-Authenticate", `Bearer realm="https://`+r.Host+`/token",service="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		case "/token":
			if r.URL.Query().Get("scope") != "repository:library/nginx:pull" {
				t.Error("unexpected pull scope")
			}
			_, _ = io.WriteString(w, `{"token":"worker-pull"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer worker-pull" {
			t.Error("worker skipped registry authorization")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v2/library/nginx/manifests/"+newDig {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, manifest)
	}))
	defer registry.Close()
	host := "example.com:5443"
	repo := host + "/library/nginx"
	if policy != "" {
		repo = "mirror.invalid/library/nginx"
	}
	newImg := repo + ":1.27"
	oldImg := repo + ":1.26@sha256:" + strings.Repeat("0", 64)
	sameTag := policy != ""
	if sameTag {
		oldImg = newImg
	} else {
		policy = "IfNotPresent"
	}
	var pullPolicy atomic.Value
	pullPolicy.Store(policy)
	var patchCalls atomic.Int32
	var patchedImage atomic.Value
	var curGen atomic.Int64
	curGen.Store(1)
	var curImg atomic.Value
	curImg.Store(oldImg)

	var annotations atomic.Value
	annotations.Store(map[string]any{})
	var unavailable atomic.Bool
	kubeSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if unavailable.Swap(false) {
			w.WriteHeader(http.StatusServiceUnavailable)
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
					if s, ok := c0["imagePullPolicy"].(string); ok {
						pullPolicy.Store(s)
					}
					if s, _ := c0["image"].(string); s != "" {
						img = s
						curImg.Store(img)
						patchedImage.Store(img)
					}
				}
			}
			annotations.Store(nextAnns)
			gen = curGen.Add(1)
			patchCalls.Add(1)
		}
		type obj = map[string]any
		w.Header().Set("Content-Type", "application/json")
		container := obj{"name": "web", "image": img, "imagePullPolicy": pullPolicy.Load()}
		template := obj{"metadata": obj{"annotations": annotations.Load(), "labels": obj{"app": "web"}}, "spec": obj{"containers": []obj{container}}}
		selector := obj{"matchLabels": obj{"app": "web"}}
		revision := obj{"deployment.kubernetes.io/revision": "2"}
		owner := func(kind, uid string) []obj {
			return []obj{{"apiVersion": "apps/v1", "kind": kind, "uid": uid, "name": "web", "controller": true}}
		}
		var response obj
		switch r.URL.Path {
		case "/apis/apps/v1/namespaces/default/deployments/web":
			response = obj{"apiVersion": "apps/v1", "kind": "Deployment",
				"metadata": obj{"name": "web", "namespace": "default", "uid": "uid-web-1", "resourceVersion": strings.Repeat("2", int(gen)), "generation": gen, "annotations": revision},
				"spec":     obj{"replicas": 1, "selector": selector, "template": template},
				"status":   obj{"observedGeneration": gen, "replicas": 1, "readyReplicas": 1, "updatedReplicas": 1, "availableReplicas": 1, "conditions": []obj{{"type": "Progressing", "status": "True", "reason": "NewReplicaSetAvailable"}}},
			}
		case "/apis/apps/v1/namespaces/default/replicasets":
			rs := obj{"metadata": obj{"namespace": "default", "uid": "rs", "annotations": revision, "labels": obj{"pod-template-hash": "r2"}, "ownerReferences": owner("Deployment", "uid-web-1")}, "spec": obj{"selector": selector, "template": template}}
			response = obj{"metadata": obj{"resourceVersion": "3"}, "items": []obj{rs}}
		case "/api/v1/namespaces/default/pods":
			digest := newDig
			if sameTag {
				digest = platform
			}
			if sameTag && gen == 1 {
				digest = nextDig
			}
			if img == newImg+".1" {
				digest = nextDig
			}
			pod := obj{"metadata": obj{"namespace": "default", "name": "web-0", "uid": "pod", "creationTimestamp": time.Now().UTC().Format(time.RFC3339Nano), "resourceVersion": "3", "labels": obj{"pod-template-hash": "r2"}, "ownerReferences": owner("ReplicaSet", "rs")},
				"spec":   obj{"containers": []obj{container}, "nodeName": "node"},
				"status": obj{"phase": "Running", "conditions": []obj{{"type": "Ready", "status": "True"}}, "containerStatuses": []obj{{"name": "web", "ready": true, "state": obj{"running": obj{}}, "imageID": repo + "@" + digest, "image": img, "restartCount": 0}}},
			}
			response = obj{"metadata": obj{"resourceVersion": "3"}, "items": []obj{pod}}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer kubeSrv.Close()

	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: kubeSrv.Certificate().Raw}))
	dir := t.TempDir()
	InitTestDB(t, dir)
	if err := sqlite.EnsureFreshSystemSecrets(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	secRaw, err := os.ReadFile(filepath.Join(dir, "system-secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	var secObj map[string]string
	if err := json.Unmarshal(secRaw, &secObj); err != nil {
		t.Fatal(err)
	}
	fk, err := fernet.DecodeKey(secObj["encryption_key"])
	if err != nil {
		t.Fatal(err)
	}
	kubeCfgObj := map[string]any{
		"apiVersion":      "v1",
		"kind":            "Config",
		"current-context": "test",
		"clusters":        []any{map[string]any{"name": "test", "cluster": map[string]any{"server": kubeSrv.URL, "certificate-authority-data": base64.StdEncoding.EncodeToString([]byte(caPEM))}}},
		"contexts":        []any{map[string]any{"name": "test", "context": map[string]any{"cluster": "test", "user": "test"}}},
		"users":           []any{map[string]any{"name": "test", "user": map[string]any{"token": "fake-bearer"}}},
	}
	kubeCfgBytes, _ := json.Marshal(kubeCfgObj)
	encKube, err := fernet.EncryptAndSign(kubeCfgBytes, fk)
	if err != nil {
		t.Fatal(err)
	}
	secJSON, _ := json.Marshal(map[string]any{"kubeconfig": string(encKube)})
	cfgJSON, _ := json.Marshal(map[string]any{"namespace": "default"})
	refJSON, _ := json.Marshal(map[string]any{"mode": "kubernetes_workload", "namespace": "default", "kind": "Deployment", "name": "web", "services": []any{map[string]any{"service": "web", "image": oldImg}}, "service_count": 1, "allow_never_pull_override": allowNever})
	srcCfgJSON, _ := json.Marshal(map[string]any{
		"registry":         host,
		"image":            "library/nginx",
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
	mustExec(`INSERT INTO deployment_environments(id,name,type,enabled,config,credential_id,created_at,updated_at) VALUES(1,'local-k8s','kubernetes',1,?,1,'2026-01-01','2026-01-01')`, string(cfgJSON))
	mustExec(`INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(1,'nginx',1,'2026-01-01','2026-01-01')`)
	mustExec(`INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,enabled,source_config,created_at,updated_at) VALUES(10,1,'img','container',1,?,'2026-01-01','2026-01-01')`, string(srcCfgJSON))
	mustExec(`INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,health_check,created_at,updated_at) VALUES(1,'web-deploy','kubernetes',1,'nginx',1,'immediate',?,'{"readiness_enabled":true,"strategy":"none","interval_seconds":1,"attempt_timeout_seconds":2,"probe_window_seconds":5,"use_system_readiness_defaults":false,"readiness_interval_seconds":1,"readiness_stable_seconds":0,"readiness_attempt_timeout_seconds":2,"readiness_timeout_seconds":60}','2026-01-01','2026-01-01')`, string(refJSON))
	mustExec(`INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'web',10,'stable','2026-01-01','2026-01-01')`)
	mustExec(`UPDATE executors SET image_reference_mode=?,auto_update_policy='all' WHERE id=1`, mode)
	if disableReadiness {
		mustExec(`UPDATE executors SET health_check='{"strategy":"none","readiness_enabled":false}' WHERE id=1`)
	}
	rawDB.Close()
	if mode == "digest" {
		// Simulate interruption after journaling a new key, before re-encrypting the runtime credential.
		var pending fernet.Key
		if err := pending.Generate(); err != nil {
			t.Fatal(err)
		}
		secObj["pending_encryption_key"] = pending.Encode()
		journal, err := json.Marshal(secObj)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "system-secrets.json"), journal, 0600); err != nil {
			t.Fatal(err)
		}
	}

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
	if _, err := q.SaveSetting(t.Context(), "system.webhook_fake_ip_cidrs", "198.18.0.0/16"); err != nil {
		t.Fatal(err)
	}
	q.Outbound.RootCAs = registry.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	q.Outbound.Lookup = func(_ context.Context, _, name string) ([]netip.Addr, error) {
		if name != "example.com" {
			return nil, fmt.Errorf("unexpected host %q", name)
		}
		return []netip.Addr{netip.MustParseAddr("198.18.0.42")}, nil
	}
	q.Outbound.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "198.18.0.42:5443" {
			return nil, fmt.Errorf("unexpected registry address %q", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, registry.Listener.Addr().String())
	}
	if pending := secObj["pending_encryption_key"]; pending != "" {
		data, err := os.ReadFile(filepath.Join(dir, "system-secrets.json"))
		if err != nil {
			t.Fatal(err)
		}
		var recovered map[string]string
		if err := json.Unmarshal(data, &recovered); err != nil || recovered["encryption_key"] != pending || recovered["pending_encryption_key"] != "" || recovered["jwt_secret"] != secObj["jwt_secret"] {
			t.Fatal("runtime did not finalize the interrupted rotation")
		}
	}
	publish := func(version, dig string) {
		t.Helper()
		if version == "1.27" {
			if n, err := q.EnqueueScheduledTrackers(t.Context(), time.Now()); err != nil || n != 1 {
				t.Fatal("schedule", n, err)
			}
		} else if _, err := q.EnqueueFetch(t.Context(), sqlite.FetchRequest{Tracker: "nginx", Mode: "manual"}, time.Now()); err != nil {
			t.Fatal(err)
		}
		fcl, err := q.Claim(t.Context(), "fetch", time.Minute, 1)
		if err != nil || fcl == nil {
			t.Fatalf("Claim fetch: cl=%v err=%v", fcl, err)
		}
		reader := func(_ context.Context, _ fetch.Input) (fetch.Result, error) {
			ch := "stable"
			return fetch.Result{
				Batch: fetch.Batch{
					Listed: []string{version},
					Items: []selection.Candidate{{
						Release: discovery.Release{Tag: version, Name: version, Version: version, Commit: &dig, URL: registry.URL},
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
	}
	publish("1.27", newDig)
	// First claim: StageDeployment must park unmanaged target for approval without patching.
	// A temporary read failure must not consume an attempt or create a plan.
	first, err := q.Claim(t.Context(), "deploy", time.Minute, 1)
	if err != nil || first == nil {
		t.Fatal(first, err)
	}
	// An unverified platform digest must not authorize a same-tag rollout.
	registryUnavailable.Store(sameTag)
	unavailable.Store(!sameTag)
	if err := harness.workers.handleDeployTask(t.Context(), *first); err != nil {
		t.Fatal(err)
	}
	chkDB, err := sql.Open("sqlite", filepath.Join(dir, "releases.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer chkDB.Close()
	var deferred int64
	wantError := "admission_evidence_unavailable"
	if sameTag {
		wantError = "kube_manifest_unverified"
	}
	if err := chkDB.QueryRow(`UPDATE tasks SET due_at=0 WHERE id=? AND state='queued' AND attempts=0 AND error_code=? AND due_at>updated_at RETURNING id`, first.ID, wantError).Scan(&deferred); err != nil {
		t.Fatalf("503 did not defer admission: %v", err)
	}
	registryUnavailable.Store(false)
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

	// Approve through the same evidence reader used by the HTTP handler.
	var ap int
	var st, lastErr, res string
	var planID int64
	var fp string
	if policy == "Never" && !allowNever {
		if err := chkDB.QueryRow(`SELECT state, error_code FROM tasks WHERE id=? AND attempts=0 AND approval_pending=0`, cl.ID).Scan(&st, &lastErr); err != nil || st != "needs_attention" || lastErr != "kube_never_pull_blocked" || pullPolicy.Load() != "Never" {
			t.Fatalf("Never override was not blocked: state=%q error=%q policy=%v err=%v", st, lastErr, pullPolicy.Load(), err)
		}
		return
	}
	if err := chkDB.QueryRow(`SELECT state, approval_pending, COALESCE(error_code,''), COALESCE(result,'') FROM tasks WHERE id=?`, cl.ID).Scan(&st, &ap, &lastErr, &res); err != nil || ap != 1 {
		t.Fatalf("expected approval_pending=1 after stage, got state=%q ap=%d error_code=%q result=%s err=%v", st, ap, lastErr, res, err)
	}
	if err := chkDB.QueryRow(`SELECT id, fingerprint FROM deployment_plans WHERE task_id=? ORDER BY id DESC LIMIT 1`, cl.ID).Scan(&planID, &fp); err != nil || planID <= 0 {
		t.Fatalf("expected pending deployment plan, got id=%d err=%v", planID, err)
	}
	const bootPw = "approval-test-password"
	if _, err := sqlite.ResetAdminPassword(t.Context(), dir, bootPw); err != nil {
		t.Fatal(err)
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
	if sameTag && pullPolicy.Load() != "Always" {
		t.Fatalf("same-tag update left imagePullPolicy=%v", pullPolicy.Load())
	}
	wantPatched := repo + "@" + newDig
	if mode == "tag" {
		wantPatched = newImg
	}
	if got, _ := patchedImage.Load().(string); got != wantPatched {
		t.Fatalf("expected patched image %q, got %q", wantPatched, got)
	}
	var obsState string
	var runID int64
	var mutStarted int
	if disableReadiness {
		if err := chkDB.QueryRow(`SELECT state FROM tasks WHERE id=? AND json_extract(result,'$.baseline_status')='pending' AND json_extract(result,'$.health_check.performed')=0 AND NOT EXISTS (SELECT 1 FROM deployment_observations WHERE task_id=tasks.id)`, cl.ID).Scan(&st); err != nil || st != "succeeded" {
			t.Fatalf("expected success without a readiness observation, state=%q err=%v", st, err)
		}
	} else if err := chkDB.QueryRow(`SELECT state FROM deployment_observations WHERE task_id=?`, cl.ID).Scan(&obsState); err != nil || obsState != "waiting" {
		t.Fatalf("expected waiting deployment_observation, got state=%q err=%v", obsState, err)
	}
	if err := chkDB.QueryRow(`SELECT COALESCE(json_extract(result,'$.run_id'),0), COALESCE(json_extract(result,'$.mutation_started'),0) FROM tasks WHERE id=?`, cl.ID).Scan(&runID, &mutStarted); err != nil || runID <= 0 || mutStarted != 1 {
		t.Fatalf("expected run_id>0 and mutation_started=1, got runID=%d mut=%d err=%v", runID, mutStarted, err)
	}
	settle := func(checkID int64) {
		t.Helper()
		if !disableReadiness {
			if ok, err := q.ObserveReadiness(t.Context(), q.MultiRuntimeReadinessProbe()); err != nil || !ok {
				t.Fatal("observe", ok, err)
			}
			if ok, err := q.FinalizeReadiness(t.Context()); err != nil || !ok {
				var health string
				_ = chkDB.QueryRow(`SELECT json_extract(result,'$.health_check') FROM tasks WHERE id=?`, checkID).Scan(&health)
				t.Fatal("finalize", ok, err, health)
			}
		}
		if checkID == cl.ID {
			unavailable.Store(true)
			if ok, err := q.RefreshBaseline(t.Context(), planEvidenceReader(q, harness.clients)); err != nil || !ok {
				t.Fatal("baseline delay", ok, err)
			}
			var delayed int64
			if err := chkDB.QueryRow(`UPDATE tasks SET result=json_set(result,'$.baseline_next_attempt',0) WHERE id=? AND state='succeeded' AND json_extract(result,'$.baseline_status')='pending' AND json_extract(result,'$.baseline_attempts')=1 AND json_extract(result,'$.baseline_next_attempt')>updated_at RETURNING id`, checkID).Scan(&delayed); err != nil {
				t.Fatal("baseline inspection should be retryable without replaying the deployment", err)
			}
		}
		if ok, err := q.RefreshBaseline(t.Context(), planEvidenceReader(q, harness.clients)); err != nil || !ok {
			t.Fatal("baseline", ok, err)
		}
		var status string
		if err := chkDB.QueryRow(`SELECT t.state||':'||p.state||':'||json_extract(result,'$.baseline_status')||':'||coalesce(json_extract(result,'$.baseline_reason'),'')||':'||coalesce(m.last_task_id=t.id AND m.baseline IS NOT NULL,0) FROM tasks t JOIN deployment_plans p ON p.task_id=t.id LEFT JOIN managed_targets m ON m.target_id=p.target_id WHERE t.id=?`, checkID).Scan(&status); err != nil || status != "succeeded:applied:verified::1" {
			t.Fatalf("baseline status: %s, err=%v", status, err)
		}
	}
	settle(cl.ID)
	if mode == "tag" && !sameTag {
		if _, err := chkDB.Exec(`UPDATE source_fetch_runs SET started_at=? WHERE tracker_source_id=10`, time.Now().Add(-time.Minute).Format("2006-01-02T15:04:05")); err != nil {
			t.Fatal(err)
		}
		publish("1.27.1", nextDig)
		next, err := q.Claim(t.Context(), "deploy", time.Minute, 1)
		if err != nil || next == nil || next.ID == cl.ID {
			t.Fatal("second deployment", next, err)
		}
		if err := harness.workers.handleDeployTask(t.Context(), *next); err != nil {
			t.Fatal(err)
		}
		if patchCalls.Load() != 2 || patchedImage.Load() != newImg+".1" {
			var reason string
			_ = chkDB.QueryRow(`SELECT coalesce(t.error_code,p.reason,'') FROM tasks t LEFT JOIN deployment_plans p ON p.task_id=t.id WHERE t.id=?`, next.ID).Scan(&reason)
			t.Fatalf("expected automatic patch, image=%v reason=%q", patchedImage.Load(), reason)
		}
		settle(next.ID)
		// A late inspection must not roll the baseline back to an older task.
		if _, err := chkDB.Exec(`UPDATE tasks SET result=json_set(result,'$.baseline_status','pending') WHERE id=?`, cl.ID); err != nil {
			t.Fatal(err)
		}
		if ok, err := q.RefreshBaseline(t.Context(), planEvidenceReader(q, harness.clients)); err != nil || !ok {
			t.Fatal("stale baseline", ok, err)
		}
		var latest int64
		if err := chkDB.QueryRow(`SELECT last_task_id FROM managed_targets WHERE executor_id=1 AND (SELECT json_extract(result,'$.baseline_status') FROM tasks WHERE id=?)='superseded'`, cl.ID).Scan(&latest); err != nil || latest != next.ID {
			t.Fatal("stale inspection changed baseline", latest, err)
		}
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
	InitTestDB(t, dir)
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
	_, err = rawDB.Exec(`INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'ssh','ssh',1,'{}','2026-01-01','2026-01-01')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,health_check,created_at,updated_at) VALUES(1,'ssh-app','ssh',1,'demo',1,'immediate','{"mode":"ssh_compose"}','{}','2026-01-01','2026-01-01')`)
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
	if _, err := rawDB.Exec(`CREATE TRIGGER reject_finish BEFORE UPDATE OF status ON executor_run_history BEGIN SELECT RAISE(ABORT,'fault'); END`); err != nil {
		t.Fatal(err)
	}
	if err := q.FinishDeploymentRun(t.Context(), *c1, 10, "no_change", "", ""); err == nil {
		t.Fatal("expected injected run failure")
	}
	var active bool
	if err := rawDB.QueryRow(`SELECT t.state='running' AND a.finished_at IS NULL AND r.status='queued' FROM tasks t JOIN task_attempts a ON a.task_id=t.id JOIN executor_run_history r ON r.id=10 WHERE t.id=?`, c1.ID).Scan(&active); err != nil || !active {
		t.Fatalf("partial settlement after injected failure: %v", err)
	}
	if _, err := rawDB.Exec(`DROP TRIGGER reject_finish`); err != nil {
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
