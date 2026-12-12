package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/worker"
	fetch "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"github.com/fernet/fernet-go"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Run only through compat/runtime/isolated-k3s.sh with its named-resource service account. Each phase has a fresh, disposable queue; the return phase is an explicitly reviewed reverse update, not a product snapshot restore.
func TestIsolatedK3sWrite(t *testing.T) {
	phase := os.Getenv("RT_K3S_PHASE")
	if phase == "" {
		t.Skip("requires isolated K3s fixture")
	}
	kind := os.Getenv("RT_K3S_KIND")
	if kind != "Deployment" && kind != "StatefulSet" && kind != "DaemonSet" {
		t.Fatal("invalid fixture kind")
	}
	ns := os.Getenv("RT_K3S_NS")
	if os.Getenv("RT_RUN_K3S_ACCEPTANCE") != "1" || !regexp.MustCompile(`^rt-go-check-[a-f0-9]{24}$`).MatchString(ns) || phase != "forward" {
		t.Fatal("invalid fixture scope")
	}
	dir := os.Getenv("RT_K3S_DIR")
	if !strings.HasPrefix(dir, "/data/temp/pi-task.") || filepath.Dir(dir) != "/data/temp" {
		t.Fatal("invalid fixture directory")
	}
	src, dst := os.Getenv("RT_K3S_OLD"), os.Getenv("RT_K3S_NEW")
	valid := regexp.MustCompile(`^docker\.io/library/nginx@sha256:[0-9a-f]{64}$`)
	if !valid.MatchString(src) || dst != "docker.io/library/nginx:1.28" || !valid.MatchString(os.Getenv("RT_K3S_NEW_INDEX")) {
		t.Fatal("invalid fixture coordinates")
	}
	tag := "1.28"
	digest := strings.Split(os.Getenv("RT_K3S_NEW_INDEX"), "@")[1]
	q, dbDir := newTestQueue(t)
	ctx := t.Context()
	access, e := os.ReadFile(filepath.Join(dir, "access.json"))
	if e != nil {
		t.Fatal(e)
	}
	secret, e := fernet.EncryptAndSign(access, q.key)
	if e != nil {
		t.Fatal(e)
	}
	sec, _ := json.Marshal(map[string]string{"kubeconfig": string(secret)})
	execQueue(t, q, `INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(99,'fixture','kubernetes_runtime','',?,'2026-01-01','2026-01-01')`, string(sec))
	cfg, _ := json.Marshal(fields{"namespace": ns})
	execQueue(t, q, `INSERT INTO runtime_connections(id,name,type,enabled,config,credential_id,created_at,updated_at) VALUES(1,'fixture','kubernetes',1,?,99,'2026-01-01','2026-01-01')`, string(cfg))
	ref := rt.WorkloadRef{Namespace: ns, Name: "fixture", Kind: kind}
	refJSON, _ := json.Marshal(fields{"namespace": ns, "name": "fixture", "kind": kind, "mode": "kubernetes_workload", "services": []any{fields{"service": "web", "image": src}}, "service_count": 1})
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'fixture','2026-01-01','2026-01-01');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_type,source_key,source_config,created_at,updated_at) VALUES(10,71,'container','image','{"registry":"docker.io","image":"library/nginx","release_channels":[{"release_channel_key":"stable","name":"stable","type":"release"}]}','2026-01-01','2026-01-01')`)
	execQueue(t, q, `INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,health_check,created_at,updated_at) VALUES(1,'fixture','kubernetes',1,'fixture',1,'immediate',?,'{"readiness_enabled":true,"strategy":"auto","interval_seconds":1,"attempt_timeout_seconds":2,"probe_window_seconds":5}','2026-01-01','2026-01-01')`, string(refJSON))
	if kind == "Deployment" {
		start := time.Now().UTC().Add(3 * time.Hour)
		execQueue(t, q, `UPDATE executors SET update_mode='maintenance_window',maintenance_window=json_object('start_time',?,'end_time',?) WHERE id=1`, start.Format("15:04"), start.Add(time.Hour).Format("15:04"))
	}
	execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'web',10,'stable','2026-01-01','2026-01-01')`)
	wire := discoveryTransport(func(r *http.Request) (*http.Response, error) {
		body := ""
		h := http.Header{}
		switch r.Method + " " + r.URL.Path {
		case "GET /token":
			body = `{"token":"fixture-token"}`
		case "GET /v2/library/nginx/tags/list":
			body = `{"tags":["` + tag + `"]}`
		case "HEAD /v2/library/nginx/manifests/" + tag:
			h.Set("Docker-Content-Digest", digest)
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
	cid, e := q.DispatchDesired(ctx, time.Now())
	if e != nil || cid == 0 {
		t.Fatal("dispatch", e)
	}
	cl := take(t, q, "deploy", 1, cid)
	raw := string(cl.Payload)
	p, e := materialJSON(&raw)
	if e != nil {
		t.Fatal(e)
	}
	coordinates := p["targets"].([]any)[0].(fields)["target"].([]any)
	if coordinates[0] != tag || coordinates[1] != digest {
		t.Fatal("fetched coordinate mismatch")
	}
	material, e := q.RuntimeMaterial(ctx, 1)
	if e != nil {
		t.Fatal(e)
	}
	k, e := rt.NewKubernetes(material)
	if e != nil {
		t.Fatal(e)
	}
	defer k.Close()
	before, e := k.Workload(ctx, ref)
	if e != nil || len(before.Containers) != 1 || before.Containers[0].Image != src {
		t.Fatal("unexpected fixture target", e)
	}
	images := map[string]rt.WorkloadImage{"web": {Image: dst}}
	plan, e := k.ReviewWorkloadUpdate(ctx, ref, images, nil)
	if e != nil || plan == nil {
		t.Fatal("review", e)
	}
	finger := plan.Fingerprint()
	readAdmission := rt.ReadKubeAdmission(source.ManifestMembership(q.DiscoverySource, nil))
	ev, e := q.ReviewKubeDeploymentTask(ctx, 1, cid, readAdmission)
	if e != nil || ev.ConfigurationHash == nil || ev.DesiredHash == nil || *ev.ConfigurationHash == *ev.DesiredHash {
		t.Fatal("live admission evidence", e)
	}
	admissionRef := ev.Configuration["target"].(fields)
	token := fixtureApprover(t, q)
	if kind == "Deployment" {
		if plan, err := q.StageDeployment(ctx, *cl, ev); err != nil || plan != nil {
			t.Fatal("expected a closed window", plan, err)
		}
		eqQuery(t, q, "maintenance_window", `SELECT error_code FROM tasks WHERE id=? AND attempts=0`, cid)
		requestRunNow(t, q, token, cid, 202)
		cl = take(t, q, "deploy", 1, cid)
	}
	review, e := q.StageDeployment(ctx, *cl, ev)
	if e != nil || review == nil || review.State != "pending" || review.Summary["configuration_diff"] == nil {
		t.Fatal("stage live admission", review, e)
	}
	if _, e = q.VerifyDeploymentApproval(ctx, *cl, ev); e == nil {
		t.Fatal("pending plan permitted")
	}
	var expectedRef fields
	if json.Unmarshal(refJSON, &expectedRef) != nil {
		t.Fatal("invalid expected target")
	}
	verifyRuntimeTargetHTTP(t, q, token, []fields{{"runtime_type": "kubernetes", "name": strings.ToLower(kind) + "/fixture", "image": src, "target_ref": expectedRef}})
	recoveryID, earlier := fixtureRecoveryPreview(t, q, token, before)
	var planID int64
	if e = q.db.QueryRow(`SELECT max(id) FROM deployment_plans WHERE task_id=?`, cid).Scan(&planID); e != nil {
		t.Fatal(e)
	}
	approveLiveKubeTask(t, q, token, cid, planID, review.Fingerprint)
	cl = take(t, q, "deploy", 1, cid)
	if n, e := q.StartAttempt(ctx, *cl); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	run, e := q.PrepareDeploymentRun(ctx, *cl, ev)
	if e != nil {
		t.Fatal(e)
	}
	baseline, _ := json.Marshal(before.SubmissionTarget(map[string]string{"web": src}))
	var receipt DeploymentWrite
	sent, e := plan.Submit(ctx, func(ctx context.Context, actual string) error {
		if actual != finger {
			return errPlanChanged
		}
		fresh, e := q.ReviewKubeDeploymentTask(ctx, 1, cid, readAdmission)
		if e != nil {
			return e
		}
		receipt, e = q.CheckpointDeploymentWrite(ctx, *cl, run, fresh, baseline)
		return e
	})
	if e != nil {
		t.Fatal("submit", e)
	}
	if e = q.HandoffReadiness(ctx, receipt, Submission{FromVersion: &src, ToVersion: &dst, Diagnostics: fields{"services": []any{fields{"service": "web", "from_version": src, "to_version": dst}}}, Target: sent.SubmissionTarget(map[string]string{"web": dst})}); e != nil {
		t.Fatal(e)
	}
	repeat, e := k.ReviewWorkloadUpdate(ctx, ref, images, nil)
	if e != nil || repeat != nil {
		t.Fatal("identical pinned image should not patch", e)
	}
	eqQuery(t, q, "waiting", `SELECT state FROM deployment_observations WHERE task_id=?`, cid)
	// Drop all database connections after the submission. Recovery must resume observation, never deployment.
	if e = q.Close(); e != nil {
		t.Fatal(e)
	}
	q, e = OpenQueue(ctx, dbDir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	replay, e := q.Claim(ctx, "deploy", time.Minute, 1)
	if e != nil || replay != nil {
		t.Fatal("submitted deployment was reclaimable", e)
	}
	material, e = q.RuntimeMaterial(ctx, 1)
	if e != nil {
		t.Fatal(e)
	}
	observer, e := rt.NewKubernetes(material)
	if e != nil {
		t.Fatal(e)
	}
	defer observer.Close()
	checkMembershipOutage(t, q, dbDir, dir, tag, dst, cid)
	probe := observer.DeploymentReadiness(source.ManifestMembership(q.DiscoverySource, nil))
	deadline := time.Now().Add(200 * time.Second)
	settled := false
	for time.Now().Before(deadline) {
		_, e = q.ObserveReadiness(ctx, probe)
		if e != nil {
			t.Fatal("observe", e)
		}
		if settled, e = q.FinalizeReadiness(ctx); e != nil {
			t.Fatal("settle", e)
		}
		if settled {
			break
		}
		time.Sleep(time.Second)
	}
	if !settled {
		var outcome, reason string
		q.db.QueryRow(`SELECT coalesce(outcome,''),coalesce(json_extract(result,'$.message'),'') FROM deployment_observations WHERE task_id=?`, cid).Scan(&outcome, &reason)
		t.Fatalf("fixture not settled: %s %s", outcome, reason)
	}
	currentSnapshot, e := observer.WorkloadAdmissionSnapshot(ctx, ref)
	if e != nil {
		t.Fatal("capture converged tagged workload", e)
	}
	currentEvidence, e := deployplan.KubeAdmissionEvidence(material, admissionRef, currentSnapshot, map[string]string{"web": dst}, []fields{}, nil, []byte(q.jwtSecret))
	if e != nil || currentEvidence.PreRolloutHash == nil || *currentEvidence.ConfigurationHash != *currentEvidence.DesiredHash {
		t.Fatal("converged artifact-backed admission", e)
	}
	eqQuery(t, q, "succeeded", `SELECT state FROM tasks WHERE id=?`, cid)
	eqQuery(t, q, "success:healthy", `SELECT final_result FROM executor_notification_intents WHERE run_id=?`, run)
	eqQuery(t, q, "auto:probe_passed", `SELECT json_extract(result,'$.services[#-1].method')||':'||json_extract(result,'$.services[#-1].message') FROM deployment_observations WHERE task_id=? AND json_type(result,'$._workload_auto_ready') IS NULL`, cid)
	eqQuery(t, q, "1", `SELECT count(*) FROM task_attempts WHERE task_id=?`, cid)
	checkLiveRecoveryRefresh(t, q, token, recoveryID, earlier, sent, dbDir, dir)
	t.Logf("%s: reviewed %s -> %s; PATCH accepted, UID=%s generation=%d->%d; stable Pod digest verified by the observer", phase, src, dst, sent.UID, before.Generation, sent.Generation)
}
