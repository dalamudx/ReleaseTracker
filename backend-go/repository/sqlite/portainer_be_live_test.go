package sqlite

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	pool "github.com/dalamudx/ReleaseTracker/backend-go/usecase/runtimeconn"
	"github.com/fernet/fernet-go"
)

// TestLivePortainerBEEdgeStackLifecycle exercises a real isolated Standalone Stack on a
// caller-supplied Portainer BE endpoint (e.g. edge/Podman 5.4.2) using an isolated registry image.
func TestLivePortainerBEEdgeStackLifecycle(t *testing.T) {
	if os.Getenv("RT_RUN_PORTAINER_BE_LIVE") != "1" {
		t.Skip("requires RT_RUN_PORTAINER_BE_LIVE=1 with dedicated Portainer BE endpoint")
	}
	baseURL := strings.TrimRight(os.Getenv("RT_PORTAINER_BE_URL"), "/")
	apiKey := strings.TrimSpace(os.Getenv("RT_PORTAINER_BE_TOKEN"))
	epID, err := strconv.ParseInt(os.Getenv("RT_PORTAINER_BE_ENDPOINT_ID"), 10, 64)
	registry := strings.TrimSpace(os.Getenv("RT_PORTAINER_BE_REGISTRY"))
	image := strings.TrimSpace(os.Getenv("RT_PORTAINER_BE_IMAGE"))
	oldTag := strings.TrimSpace(os.Getenv("RT_PORTAINER_BE_OLD_TAG"))
	newTag := strings.TrimSpace(os.Getenv("RT_PORTAINER_BE_NEW_TAG"))
	newDigest := strings.TrimSpace(os.Getenv("RT_PORTAINER_BE_NEW_DIGEST"))
	if err != nil || baseURL == "" || apiKey == "" || epID <= 0 || registry == "" || image == "" || oldTag == "" || newTag == "" || newDigest == "" {
		t.Fatal("missing or invalid RT_PORTAINER_BE_* environment variables")
	}

	httpClient := &http.Client{Timeout: 90 * time.Second}
	apiCall := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, baseURL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-API-Key", apiKey)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	rnd := make([]byte, 4)
	_, _ = rand.Read(rnd)
	stackName := "rt-be-go-" + hex.EncodeToString(rnd)
	imgOld := registry + "/" + image + ":" + oldTag
	imgNew := registry + "/" + image + ":" + newTag
	compose := "services:\n  worker:\n    image: " + imgOld + "\n    command: [\"sleep\", \"3600\"]\n  api:\n    image: " + imgOld + "\n    command: [\"sleep\", \"3600\"]\n"

	sc, raw := apiCall("POST", fmt.Sprintf("/api/stacks/create/standalone/string?endpointId=%d", epID), map[string]any{
		"name":             stackName,
		"stackFileContent": compose,
		"env":              []any{},
	})
	if sc != 200 && sc != 201 {
		t.Fatalf("create isolated test stack: %d %s", sc, string(raw))
	}
	var created struct{ Id int64 }
	if err := json.Unmarshal(raw, &created); err != nil || created.Id <= 0 {
		t.Fatalf("decode created stack: %v %s", err, string(raw))
	}
	stackID := created.Id
	t.Logf("created isolated test stack id=%d name=%s on endpoint=%d", stackID, stackName, epID)
	t.Cleanup(func() {
		dc, draw := apiCall("DELETE", fmt.Sprintf("/api/stacks/%d?endpointId=%d", stackID, epID), nil)
		if dc != 200 && dc != 204 {
			t.Errorf("cleanup test stack %d failed: %d %s", stackID, dc, string(draw))
		}
		_, sraw := apiCall("GET", "/api/stacks", nil)
		var stacks []map[string]any
		_ = json.Unmarshal(sraw, &stacks)
		for _, s := range stacks {
			if fmt.Sprint(s["Name"]) == stackName {
				t.Errorf("test stack %s still present after cleanup", stackName)
			}
		}
		t.Logf("cleaned up isolated test stack id=%d name=%s", stackID, stackName)
	})

	ctx := t.Context()
	mat := runtimeconn.Material{
		Kind:    "portainer",
		Config:  map[string]any{"base_url": baseURL, "endpoint_id": json.Number(strconv.FormatInt(epID, 10))},
		Secrets: map[string]any{"api_key": apiKey},
	}
	client, err := rt.NewPortainer(mat)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// 1. Verify stable engine identity (handles Podman random /docker/info ID drift)
	eng1, err := client.StackEngineIdentity(ctx, epID)
	if err != nil {
		t.Fatalf("StackEngineIdentity #1: %v", err)
	}
	eng2, err := client.StackEngineIdentity(ctx, epID)
	if err != nil || eng1 != eng2 {
		t.Fatalf("StackEngineIdentity unstable: %q vs %q (err=%v)", eng1, eng2, err)
	}
	t.Logf("engine identity verified: %s", eng1)

	ref := rt.StackRef{Endpoint: epID, ID: stackID, Name: stackName}
	var beforeEv rt.StackEvidence
	for i := 0; i < 30; i++ {
		rev, e := client.ReviewStackImages(ctx, ref, nil)
		if e == nil {
			ev, e2 := rev.CaptureNative(ctx)
			if e2 == nil && len(ev.Services) == 2 {
				beforeEv = ev
				break
			}
		}
		time.Sleep(time.Second)
	}
	if len(beforeEv.Services) != 2 {
		t.Fatal("isolated stack native inventory did not converge")
	}
	t.Logf("before native: api=%s worker=%s", beforeEv.Services["api"].ImageID, beforeEv.Services["worker"].ImageID)

	// 2. Partial binding tag change must fail-closed before any remote write
	partialRev, err := client.ReviewStackImages(ctx, ref, map[string]string{"api": imgNew})
	if err != nil {
		t.Fatalf("partial ReviewStackImages: %v", err)
	}
	chkCalled := false
	if err := partialRev.SubmitImages(ctx, beforeEv, func(context.Context) error { chkCalled = true; return nil }); !errors.Is(err, rt.ErrUnselectedStackPull) || chkCalled {
		t.Fatalf("expected ErrUnselectedStackPull without checkpoint, got err=%v chkCalled=%v", err, chkCalled)
	}

	// 3. Full-binding queue workflow: stage -> approve -> submit -> readiness -> snapshot restore
	q, token, _ := runExecutorFixture(t)
	secret, err := fernet.EncryptAndSign([]byte(apiKey), q.key)
	if err != nil {
		t.Fatal(err)
	}
	secJSON, _ := json.Marshal(fields{"api_key": string(secret)})
	cfgJSON, _ := json.Marshal(fields{"base_url": baseURL, "endpoint_id": epID})
	refJSON, _ := json.Marshal(fields{"mode": "portainer_stack", "endpoint_id": epID, "stack_id": stackID, "stack_name": stackName, "stack_type": "standalone"})
	execQueue(t, q, `INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(99,'be-live','portainer_runtime','',?,'now','now')`, string(secJSON))
	execQueue(t, q, `UPDATE runtime_connections SET type='portainer',config=?,credential_id=99 WHERE id=1`, string(cfgJSON))
	execQueue(t, q, `UPDATE executors SET runtime_type='portainer',tracker_source_id=NULL,channel_name=NULL,target_ref=?,image_selection_mode='use_tracker_image_and_tag',health_check='{"readiness_enabled":true,"use_system_readiness_defaults":false,"readiness_timeout_seconds":120,"readiness_interval_seconds":2,"readiness_stable_seconds":1}' WHERE id=1`, string(refJSON))
	execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'api',10,'stable','now','now'),(1,'worker',10,'stable','now','now')`)
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.registry',?,'$.image',?) WHERE id=10`, registry, image)
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		c := selection.Candidate{Release: discovery.Release{Tag: newTag, Name: newTag, Version: newTag, Commit: &newDigest}, Kind: "container", Digest: &newDigest}
		if e := saveCandidates(ctx, tx, 10, "container", []string{newTag}, []selection.Candidate{c}, "2026-12-09"); e != nil {
			return e
		}
		return refreshSourceSelections(ctx, tx, 10, "2026-12-09")
	}); err != nil {
		t.Fatal(err)
	}

	enq, err := q.RunExecutor(ctx, token, 1)
	if err != nil {
		t.Fatalf("RunExecutor: %v", err)
	}
	clients := pool.New(q, rt.NewPortainer)
	defer func() {
		if cerr := clients.Shutdown(ctx); cerr != nil {
			t.Error(cerr)
		}
	}()
	read := func(ctx context.Context, executor, task int64) (deployplan.Evidence, error) {
		return q.ReviewStackDeploymentTask(ctx, executor, task, rt.StackAdmissionReader(clients, executor))
	}
	cl := take(t, q, "deploy", 1, enq.ID)
	ev, err := read(ctx, 1, enq.ID)
	if err != nil {
		t.Fatalf("review stack task: %v", err)
	}
	plan, err := q.StageDeployment(ctx, *cl, ev)
	if err != nil || plan == nil || plan.State != "pending" {
		t.Fatalf("StageDeployment: %v %+v", err, plan)
	}
	approveLiveTask(t, q, token, enq.ID, plan.ID, plan.Fingerprint, read)
	cl = take(t, q, "deploy", 1, enq.ID)
	fresh, err := read(ctx, 1, enq.ID)
	if err != nil {
		t.Fatalf("fresh review: %v", err)
	}
	if _, err := q.VerifyDeploymentApproval(ctx, *cl, fresh); err != nil {
		t.Fatalf("VerifyDeploymentApproval: %v", err)
	}
	if n, err := q.StartAttempt(ctx, *cl); n != 1 || err != nil {
		t.Fatalf("StartAttempt: %d %v", n, err)
	}
	runID, err := q.PrepareDeploymentRun(ctx, *cl, fresh)
	if err != nil {
		t.Fatalf("PrepareDeploymentRun: %v", err)
	}
	w, err := q.SubmitStackDeployment(ctx, *cl, runID, rt.SubmitStackDeployment)
	if err != nil {
		t.Fatalf("SubmitStackDeployment: %v", err)
	}
	if err := q.HandoffReadiness(ctx, w, Submission{}); err != nil {
		t.Fatalf("HandoffReadiness: %v", err)
	}

	probe := q.MultiRuntimeReadinessProbe()
	for i := 0; i < 60; i++ {
		_, _ = q.ObserveReadiness(ctx, probe)
		_, _ = q.FinalizeReadiness(ctx)
		var st string
		_ = q.db.QueryRow(`SELECT state FROM tasks WHERE id=?`, enq.ID).Scan(&st)
		if st == "succeeded" {
			break
		}
		if st == "failed" || st == "needs_attention" {
			var res string
			_ = q.db.QueryRow(`SELECT result FROM tasks WHERE id=?`, enq.ID).Scan(&res)
			t.Fatalf("deploy task ended in %s: %s", st, res)
		}
		time.Sleep(2 * time.Second)
	}
	eqQuery(t, q, "succeeded", `SELECT state FROM tasks WHERE id=?`, enq.ID)

	revAfterDeploy, err := client.ReviewStackImages(ctx, ref, nil)
	if err != nil {
		t.Fatal(err)
	}
	deployEv, err := revAfterDeploy.CaptureNative(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantPinned := registry + "/" + image + "@" + newDigest
	if deployEv.Services["api"].Image != wantPinned || deployEv.Services["worker"].Image != wantPinned || deployEv.Services["api"].ImageID == beforeEv.Services["api"].ImageID || deployEv.Services["worker"].ImageID == beforeEv.Services["worker"].ImageID {
		t.Fatalf("deployed containers did not move to %s: %+v", imgNew, deployEv)
	}
	t.Logf("after deploy native: api=%s worker=%s", deployEv.Services["api"].ImageID, deployEv.Services["worker"].ImageID)

	// 4. Snapshot recovery with fingerprint guard & unbound-service guard
	var snapID int64
	if err := q.db.QueryRow(`SELECT id FROM executor_snapshots WHERE executor_id=1 AND trigger='pre_update' ORDER BY id DESC LIMIT 1`).Scan(&snapID); err != nil {
		t.Fatal(err)
	}
	var prev recovery.Preview
	if err := json.Unmarshal(liveKubeRollbackHTTP(t, q, token, "/preview", fields{"snapshot_id": snapID, "include_diff": true}, 200), &prev); err != nil || !prev.Valid || prev.Diff == nil || prev.Diff.Fingerprint == nil {
		t.Fatalf("recovery preview invalid: %v %+v", err, prev.Validation)
	}
	// Wrong fingerprint rejected 409
	liveKubeRollbackHTTP(t, q, token, "", fields{"snapshot_id": snapID, "review_fingerprint": strings.Repeat("0", 64)}, 409)
	// Unbinding worker blocks recovery preview and submit 409
	execQueue(t, q, `DELETE FROM executor_service_bindings WHERE executor_id=1 AND service='worker'`)
	var partialPrev recovery.Preview
	if err := json.Unmarshal(liveKubeRollbackHTTP(t, q, token, "/preview", fields{"snapshot_id": snapID, "include_diff": true}, 200), &partialPrev); err != nil || partialPrev.Valid {
		t.Fatalf("expected invalid preview when worker unbound: %v %+v", err, partialPrev)
	}
	liveKubeRollbackHTTP(t, q, token, "", fields{"snapshot_id": snapID, "review_fingerprint": *prev.Diff.Fingerprint}, 409)
	execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'worker',10,'stable','now','now')`)

	// Submit valid recovery and execute
	liveKubeRollbackHTTP(t, q, token, "", fields{"snapshot_id": snapID, "review_fingerprint": *prev.Diff.Fingerprint}, 202)
	var recID int64
	if err := q.db.QueryRow(`SELECT id FROM tasks WHERE kind='recover' AND state='queued'`).Scan(&recID); err != nil {
		t.Fatal(err)
	}
	rcl, err := q.Claim(ctx, "recover", 3*time.Minute, 1)
	if err != nil || rcl == nil || rcl.ID != recID {
		t.Fatalf("Claim recover: %v %v", rcl, err)
	}
	if err := q.ExecuteClaimedKubeRecovery(ctx, *rcl, rt.PrepareStackRecovery); err != nil {
		t.Fatalf("ExecuteClaimedKubeRecovery: %v", err)
	}
	eqQuery(t, q, "succeeded", `SELECT state FROM tasks WHERE id=?`, recID)

	var restoredEv rt.StackEvidence
	for i := 0; i < 30; i++ {
		revR, e := client.ReviewStackImages(ctx, ref, nil)
		if e == nil {
			evR, e2 := revR.CaptureNative(ctx)
			if e2 == nil && evR.Services["api"].ImageID == beforeEv.Services["api"].ImageID && evR.Services["worker"].ImageID == beforeEv.Services["worker"].ImageID {
				restoredEv = evR
				break
			}
		}
		time.Sleep(time.Second)
	}
	if restoredEv.Services["api"].ImageID != beforeEv.Services["api"].ImageID || restoredEv.Services["worker"].ImageID != beforeEv.Services["worker"].ImageID {
		t.Fatalf("restored stack did not return to %s: got %+v want %+v", imgOld, restoredEv, beforeEv)
	}
	t.Logf("after restore native: api=%s worker=%s", restoredEv.Services["api"].ImageID, restoredEv.Services["worker"].ImageID)
}
