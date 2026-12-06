package runtimeprobe

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKubeAdmissionReader(t *testing.T) {
	a, b := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	pin := "nginx@" + a
	ref := map[string]any{"mode": "kubernetes_workload", "kind": "Deployment", "name": "fixture", "namespace": "test"}
	object := map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{"name": "fixture", "namespace": "test", "uid": "workload", "resourceVersion": "1", "generation": 1, "annotations": map[string]any{"key": "outer"}}, "spec": map[string]any{"replicas": 1, "selector": map[string]any{"matchLabels": map[string]any{"app": "fixture"}}, "template": map[string]any{"metadata": map[string]any{"annotations": map[string]any{"key": "inner"}, "labels": map[string]any{"key": "label"}}, "spec": map[string]any{"containers": []any{map[string]any{"name": "web", "image": pin}, map[string]any{"name": "peer", "image": pin}}}}}}
	calls := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Path != "/apis/apps/v1/namespaces/test/deployments/fixture" {
			t.Error("unexpected runtime request")
			w.WriteHeader(405)
			return
		}
		json.NewEncoder(w).Encode(object)
	}))
	defer srv.Close()
	k := &Kubernetes{client: srv.Client(), base: srv.URL, namespaces: []string{"test"}}
	m := runtimeconn.Material{Kind: "kubernetes", Config: map[string]any{"in_cluster": true}}
	selected := map[string]any{"source_id": json.Number("10"), "channel": "stable", "target": []any{"1.28", b}}
	bindings := deployplan.BoundServices{"web": {Tag: "1.28", Digest: b, Selection: "replace_tag_on_current_image", Reference: "tag", Proofs: []deployplan.SSHProofSubject{{Selected: selected, Channel: map[string]any{}, Rank: 0}}}}
	verified := 0
	v, e := k.readAdmission(t.Context(), m, ref, []byte("test-only"), bindings, func(_ context.Context, id int64, image, target, actual string) string {
		verified++
		if id != 10 || image != "nginx:1.28" || target != b || actual != a {
			t.Error("wrong immutable source query")
		}
		return "confirmed"
	})
	if e != nil || calls != 1 || verified != 1 || len(v.VersionEvidence) != 1 || v.VersionEvidence[0]["same_artifact"] != true || len(v.Markers) != 1 || v.Markers[0]["key"] != "label" {
		t.Fatal("live evidence assembly", e, calls, verified)
	}
	if v.ConfigurationHash == nil || v.DesiredHash == nil || *v.ConfigurationHash == *v.DesiredHash {
		t.Fatal("target diff missing")
	}
	diff, err := json.Marshal(v.ConfigurationDiff)
	if err != nil || strings.Contains(string(diff), "peer") {
		t.Fatal("unbound peer changed")
	}
	for _, membership := range []string{"different", "unavailable"} {
		v, e := k.readAdmission(t.Context(), m, ref, []byte("test-only"), bindings, func(context.Context, int64, string, string, string) string { return membership })
		if e != nil || len(v.VersionEvidence) != 1 || v.VersionEvidence[0]["same_artifact"] != false {
			t.Fatal("unproven artifact accepted", membership, e)
		}
	}
	selected["source_id"] = json.Number("invalid")
	v, e = k.readAdmission(t.Context(), m, ref, []byte("test-only"), bindings, func(context.Context, int64, string, string, string) string { return "confirmed" })
	if e == nil || v.Runtime != "" {
		t.Fatal("invalid proof returned partial evidence")
	}
}
