package bootstrap

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/worker"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
)

func TestExecutorDraftPreviewKube(t *testing.T) {
	ctx := t.Context()
	const tag = "1.28"
	digest := "sha256:" + strings.Repeat("a", 64)
	var reads atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/apis/apps/v1/namespaces/test/deployments/web" || r.Header.Get("Authorization") != "Bearer runtime-fixture" {
			t.Error("unexpected runtime operation")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		reads.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"test","uid":"fixture","generation":1,"resourceVersion":"1"},"spec":{"selector":{"matchLabels":{"app":"web"}},"template":{"metadata":{"labels":{"app":"web"}},"spec":{"containers":[{"name":"web","image":%q,"env":[{"name":"PASSWORD","value":"workload-private-fixture"}]},{"name":"peer","image":%q}]}}}}`, "registry.invalid/nginx@"+digest, "registry.invalid/peer@"+digest)
	}))
	defer srv.Close()
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	kube := fmt.Sprintf(`{"apiVersion":"v1","kind":"Config","current-context":"test","clusters":[{"name":"test","cluster":{"server":%q,"certificate-authority-data":%q}}],"contexts":[{"name":"test","context":{"cluster":"test","user":"test"}}],"users":[{"name":"test","user":{"token":"runtime-fixture"}}]}`, srv.URL, ca)
	secrets, err := json.Marshal(map[string]string{"kubeconfig": kube})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	initWorkerTestDB(t, dir)
	if err := sqlite.EnsureFreshSystemSecrets(ctx, dir); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(1,'nginx',1,'now','now');
INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,enabled,source_config,created_at,updated_at) VALUES(10,1,'img','container',1,'{"registry":"registry.invalid","image":"nginx","release_channels":[{"name":"stable","release_channel_key":"stable","type":"release"}]}','now','now');
INSERT INTO runtime_connections(id,name,type,enabled,config,secrets,created_at,updated_at) VALUES(1,'isolated','kubernetes',1,'{"namespace":"test"}',?,'now','now')`, string(secrets))
	if err != nil {
		t.Fatal(err)
	}
	q, err := sqlite.OpenQueue(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if _, err := q.EnqueueFetch(ctx, sqlite.FetchRequest{Tracker: "nginx", Mode: "manual"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	claim, err := q.Claim(ctx, "fetch", time.Minute, 1)
	if err != nil || claim == nil {
		t.Fatal("claim fixture fetch", err)
	}
	fixtureFetch := func(context.Context, fetch.Input) (fetch.Result, error) {
		return fetch.Result{Batch: fetch.Batch{Listed: []string{tag}, Items: []selection.Candidate{{Kind: "container", Release: discovery.Release{Tag: tag, Name: tag, Version: tag, Commit: &digest}, Digest: &digest}}}}, nil
	}
	if err := worker.FetchHandler(q, fetch.Execute(q, fixtureFetch))(ctx, *claim); err != nil {
		t.Fatal(err)
	}

	out, err := executorDraftPreview(q)(ctx, nil, executormgmt.ExecutorInput{
		Name: "unsaved", RuntimeType: "kubernetes", RuntimeConnectionID: 1, ImageReferenceMode: "tag",
		TargetRef:       map[string]any{"mode": "kubernetes_workload", "namespace": "test", "kind": "Deployment", "name": "web"},
		ServiceBindings: []executormgmt.ServiceBindingInput{{Service: "web", TrackerSourceID: 10, ChannelName: "stable"}},
	})
	if err != nil || out["mutation_performed"] != false || out["comparison_error"] != nil || reads.Load() != 1 {
		t.Fatalf("workload preview failed: %v (reads %d): %v", out, reads.Load(), err)
	}
	wire, err := json.Marshal(out["configuration_diff"])
	var diff struct {
		Scope string `json:"scope"`
		Lines []struct {
			Operation, Path, Value string
			Redacted               bool
		} `json:"lines"`
	}
	if err != nil || json.Unmarshal(wire, &diff) != nil || diff.Scope != "workload_spec" || len(diff.Lines) != 2 || diff.Lines[0].Operation != "-" || diff.Lines[1].Operation != "+" || diff.Lines[1].Path != "/spec/template/spec/containers/web/image" || diff.Lines[1].Value != `"registry.invalid/nginx:1.28"` || diff.Lines[1].Redacted {
		t.Fatalf("unexpected workload diff: %s", wire)
	}
	for _, private := range []string{"PASSWORD", "workload-private-fixture", "runtime-fixture", "peer"} {
		if strings.Contains(string(wire), private) {
			t.Fatal("diff exposed unrelated or private data")
		}
	}
	var count int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM executors)+(SELECT count(*) FROM tasks WHERE kind<>'fetch')+(SELECT count(*) FROM deployment_plans)+(SELECT count(*) FROM executor_snapshots)`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("preview wrote state: %d, %v", count, err)
	}
}
