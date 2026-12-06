package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestReleasedConfigurationImages(t *testing.T) {
	path := os.Getenv("RT_CONFIGURATION_IMAGES")
	if path == "" {
		t.Skip("requires released configuration image projections")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Runtime, Name, Raw  string
		Detail, Ref, Images map[string]any
		Containers          []map[string]any
		Failed              bool
		Status, Calls       int
	}
	if json.Unmarshal(raw, &cases) != nil || len(cases) != 26 {
		t.Fatal("incomplete oracle")
	}
	for _, c := range cases {
		t.Run(c.Runtime+"/"+c.Name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" {
					t.Error("unexpected mutation")
					http.Error(w, "method", 405)
					return
				}
				if c.Runtime == "kubernetes" {
					resource := map[string]string{"Deployment": "deployments", "StatefulSet": "statefulsets", "DaemonSet": "daemonsets"}[text(c.Ref["kind"])]
					if r.URL.Path != "/prefix/apis/apps/v1/namespaces/allowed/"+resource+"/fixture" || r.Header.Get("Authorization") != "Bearer fixture-a" {
						t.Error("wrong workload request", r.URL.Path)
					}
					json.NewEncoder(w).Encode(map[string]any{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": c.Containers}}}})
					return
				}
				if r.Header.Get("X-API-Key") != "fixture-key" || r.URL.Query().Get("endpointId") != "1" {
					t.Error("wrong stack identity")
				}
				w.WriteHeader(c.Status)
				switch r.URL.Path {
				case "/api/stacks/2":
					json.NewEncoder(w).Encode(c.Detail)
				case "/api/stacks/2/file":
					json.NewEncoder(w).Encode(map[string]any{"StackFileContent": c.Raw})
				default:
					t.Error("unexpected stack request", r.URL.Path)
				}
			}))
			defer server.Close()
			var images any
			var readErr error
			if c.Runtime == "kubernetes" {
				m := kubeMaterial(t, server, "a", "")
				m.Config["namespace"] = "allowed"
				client, err := NewKubernetes(m)
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				images, readErr = client.WorkloadImages(t.Context(), WorkloadRef{Namespace: text(c.Ref["namespace"]), Kind: text(c.Ref["kind"]), Name: text(c.Ref["name"])})
			} else {
				client, err := newPortainer(domain.Material{Kind: "portainer", Config: map[string]any{"base_url": server.URL, "endpoint_id": 1, "read_retries": 0}, Secrets: map[string]any{"api_key": "fixture-key"}}, server.Client().Transport)
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				images, readErr = client.StackImages(t.Context(), StackRef{Endpoint: 1, ID: 2, Name: "fixture"})
			}
			if (readErr != nil) != c.Failed {
				t.Fatal(images, readErr, c.Failed)
			}
			if !c.Failed {
				got, _ := json.Marshal(images)
				want, _ := json.Marshal(c.Images)
				if string(got) != string(want) {
					t.Fatalf("got %s; released %s", got, want)
				}
			}
			if int(calls.Load()) != c.Calls {
				t.Fatal("unexpected upstream read count", calls.Load(), c.Calls)
			}
		})
	}
}

func TestStackDisplayImages(t *testing.T) {
	for _, c := range []struct{ name, raw, want string }{
		{"mixed-keys", "services: {123: {image: nginx}, web: {image: nginx}}", `{"web":"nginx"}`},
		{"legacy-bool", "services: {on: {image: nginx}, web: {image: on}}", `{"web":null}`},
		{"quoted-bool", "services: {'on': {image: 'on'}, n: {image: y}}", `{"n":"y","on":"on"}`},
		{"duplicate-image", "services: {web: {image: first, image: last}}", `{"web":"last"}`},
		{"merge", "x: &base {image: nginx}\nservices: {web: {<<: *base}}", `{"web":"nginx"}`},
		{"normalized-names", "services: {' web ': {image: first}, web: {image: last}}", `{"web":"last"}`},
		{"reversed-names", "services: {web: {image: first}, ' web ': {image: last}}", `{"web":"last"}`},
		{"duplicate-position", "services: {web: {image: first}, ' web ': {image: second}, web: {image: last}}", `{"web":"second"}`},
		{"service-merge", "x: &base {' web ': {image: first}}\nservices: {web: {image: last}, <<: *base}", `{"web":"last"}`},
		{"service-alias", "x: &base {web: {image: nginx}}\nservices: *base", `{"web":"nginx"}`},
		{"cycle", "services: &s {web: *s}", `{}`},
		{"multiple-documents", "services: {}\n---\nservices: {web: {image: nginx}}", `{}`},
		{"invalid", "services: [", `{}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, _ := json.Marshal(stackDisplayImages(c.raw))
			if string(got) != c.want {
				t.Fatalf("got %s; want %s", got, c.want)
			}
		})
	}
}
