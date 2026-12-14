package sqlite

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// Use the real Go controller, administrator session, scoped SQL lookup and Kubernetes GET. Only the upstream server and its credential are fixture-local.
func checkRecoveryHTTP(t *testing.T, q *Queue, token string, eid, a, b, task int64, old, fresh string, spec fields) {
	t.Helper()
	var reads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/apis/apps/v1/namespaces/fixture/deployments/fixture" || r.Header.Get("Authorization") != "Bearer fixture-only" {
			t.Error("unexpected runtime operation")
			w.WriteHeader(403)
			return
		}
		reads.Add(1)
		json.NewEncoder(w).Encode(fields{"kind": "Deployment", "apiVersion": "apps/v1", "metadata": fields{"uid": "one", "name": "fixture", "namespace": "fixture", "generation": 4, "resourceVersion": "17"}, "spec": spec})
	}))
	defer server.Close()
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	kube := fmt.Sprintf(`{"apiVersion":"v1","kind":"Config","current-context":"f","clusters":[{"name":"f","cluster":{"server":%q,"certificate-authority-data":%q}}],"contexts":[{"name":"f","context":{"cluster":"f","user":"f"}}],"users":[{"name":"f","user":{"token":"fixture-only"}}]}`, server.URL, ca)
	router := gin.New()
	controller.RegisterKubeRollback(router, q, func(ctx context.Context, m runtimeconn.Material, ref, snap fields) (recovery.Comparison, error) {
		m.Config = fields{"namespace": "fixture"}
		m.Secrets = fields{"kubeconfig": kube}
		return runtimeprobe.ReadKubeRecovery(ctx, m, ref, snap)
	})
	post := func(suffix string, p fields, auth string, status int) fields {
		t.Helper()
		var raw []byte
		if p != nil {
			raw, _ = json.Marshal(p)
		}
		req := httptest.NewRequest("POST", fmt.Sprintf("/api/executors/%d/rollback%s", eid, suffix), bytes.NewReader(raw))
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("unexpected HTTP %d, expected %d", w.Code, status)
		}
		var body fields
		if json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatal("invalid response")
		}
		return body
	}
	post("", nil, token, 409)
	post("", fields{"snapshot_id": a}, token, 409)
	post("/preview", fields{"snapshot_id": a}, "", 401)
	if reads.Load() != 0 {
		t.Fatal("invalid request reached runtime")
	}
	preview := post("/preview", fields{"snapshot_id": a, "include_diff": true, "recovery_scope": "workload_spec"}, token, 200)
	diff := preview["configuration_diff"].(fields)
	if diff["review_fingerprint"] != fresh || preview["mutation_performed"] != false || len(diff["lines"].([]any)) != 4 {
		t.Fatal("refreshed HTTP review differs from release")
	}
	post("", fields{"snapshot_id": a, "review_fingerprint": old, "recovery_scope": "workload_spec"}, token, 409)
	post("", fields{"snapshot_id": b, "review_fingerprint": fresh, "recovery_scope": "workload_spec"}, token, 409)
	receipt := post("", fields{"snapshot_id": a, "review_fingerprint": fresh, "recovery_scope": "workload_spec"}, token, 202)
	if receipt["task_id"] != float64(task) || receipt["status"] != "queued" || reads.Load() != 4 {
		t.Fatal("unexpected HTTP receipt or number of GETs")
	}
	if err := q.DeleteExecutorSnapshot(t.Context(), token, eid, a); err != ErrSnapshotInUse {
		t.Fatal("queued snapshot not protected", err)
	}
	detail, err := q.SnapshotDetail(t.Context(), token, eid, a)
	if err != nil || detail["recovery_task_id"] != task {
		t.Fatal("missing queued recovery reference", err)
	}
}
