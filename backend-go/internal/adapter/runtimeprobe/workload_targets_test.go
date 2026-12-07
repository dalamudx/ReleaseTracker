package runtimeprobe

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWorkloadDiscoveryBounds(t *testing.T) {
	outside := 0
	fail := false
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if fail && strings.HasSuffix(r.URL.Path, "/daemonsets") {
			http.Error(w, "private-upstream-detail", 403)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/deployments") {
			w.Write([]byte(`{"items":[{"metadata":{"name":"owned","namespace":"here","annotations":{"meta.helm.sh/release-namespace":"elsewhere","meta.helm.sh/release-name":"unit"},"labels":{"app.kubernetes.io/managed-by":"Helm"}}}]}`))
			return
		}
		w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()
	k := Kubernetes{base: srv.URL, client: srv.Client(), namespaces: []string{"here"}}
	read := func(context.Context, string, string) map[string]string { outside++; return nil }
	v, e := k.WorkloadTargets(t.Context(), nil, read)
	if e != nil || len(v) != 1 || outside != 0 || calls != 3 {
		t.Fatal("unexpected cross-namespace lookup", e)
	}
	fail = true
	v, e = k.WorkloadTargets(t.Context(), nil, read)
	if e == nil || v != nil || outside != 0 || calls != 6 || strings.Contains(e.Error(), "private") {
		t.Fatal("partial inventory or upstream error exposed")
	}
}

func TestDiscoveryChartLabel(t *testing.T) {
	for _, tc := range [][3]string{{"rt-chart-v1.2.3-beta.2+one", "rt-chart", "v1.2.3-beta.2+one"}, {"rt-1.0.0-a-2.0.0", "", ""}, {"fixture", "fixture", ""}, {"rt-01.0.0", "", ""}} {
		n, v := SplitDisplayChart(tc[0])
		if n != tc[1] || v != tc[2] {
			t.Fatal(tc, n, v)
		}
	}
}
func TestReleasedWorkloadTargets(t *testing.T) {
	dir := os.Getenv("RT_KUBE_PROBE")
	if dir == "" {
		t.Skip("requires runtime-kube released admin oracle")
	}
	b, e := os.ReadFile(filepath.Join(dir, "kube-targets.json"))
	if e != nil {
		t.Fatal(e)
	}
	var fixture struct {
		Workloads []struct {
			Kind, Name          string
			Labels, Annotations map[string]string
			Containers          []map[string]string
		}
		Cases []struct {
			Label     string
			Namespace *string
			Config    map[string]any
			Metadata  map[string]string
			Reads     []string
			Status    int
			Body      map[string]any
		}
	}
	if json.Unmarshal(b, &fixture) != nil || len(fixture.Cases) != 7 {
		t.Fatal("invalid oracle")
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Label, func(t *testing.T) {
			if tc.Status == 422 {
				return
			} // Empty query is rejected by the HTTP controller.
			requests := []string{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.URL.Path)
				parts := strings.Split(r.URL.Path, "/")
				if len(parts) != 7 || r.Method != "GET" || len(tc.Reads) != 1 || parts[5] != tc.Reads[0] {
					t.Error("unexpected workload request")
					w.WriteHeader(400)
					return
				}
				items := []map[string]any{}
				for _, doc := range fixture.Workloads {
					if strings.ToLower(doc.Kind)+"s" != parts[6] {
						continue
					}
					items = append(items, map[string]any{"metadata": map[string]any{"name": doc.Name, "namespace": parts[5], "labels": doc.Labels, "annotations": doc.Annotations}, "spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": doc.Containers}}}})
				}
				json.NewEncoder(w).Encode(map[string]any{"items": items})
			}))
			defer srv.Close()
			k := Kubernetes{base: srv.URL, client: srv.Client(), namespaces: runtimeconn.ConfiguredNamespaces(tc.Config)}
			metadataCalls := 0
			items, err := k.WorkloadTargets(t.Context(), tc.Namespace, func(_ context.Context, ns, name string) map[string]string {
				metadataCalls++
				if ns != tc.Reads[0] || name != "unit" {
					t.Fatal("wrong release")
				}
				return tc.Metadata
			})
			if tc.Status != 200 {
				if err == nil || "Runtime discovery failed: "+err.Error() != tc.Body["detail"] || len(requests) != 0 || metadataCalls != 0 {
					t.Fatal("namespace rejection differs", err)
				}
				return
			}
			var got any
			wire, e := json.Marshal(items)
			if e != nil || json.Unmarshal(wire, &got) != nil || err != nil || !reflect.DeepEqual(got, tc.Body["items"]) || len(requests) != 3 || metadataCalls != 1 {
				t.Fatal("workload target listing differs", err, got, tc.Body)
			}
			for i, kind := range []string{"deployments", "statefulsets", "daemonsets"} {
				if requests[i] != "/apis/apps/v1/namespaces/"+tc.Reads[0]+"/"+kind {
					t.Fatal(requests)
				}
			}
		})
	}
}
