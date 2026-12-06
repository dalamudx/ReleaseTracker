package runtimeprobe

import (
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestEngineContainerImage(t *testing.T) {
	for _, kind := range []string{"docker", "podman"} {
		for _, c := range []struct {
			name, container, image, want string
			status, calls                int
			err                          error
		}{
			{"configured", `{"Config":{"Image":"nginx:1","Env":["private-sentinel"]},"ImageName":"other","Image":"id"}`, "", "nginx:1", 200, 1, nil},
			{"inspect-name", `{"Config":{"Image":" "},"ImageName":"nginx:2","Image":"id"}`, "", "nginx:2", 200, 1, nil},
			{"first-tag", `{"Image":"id"}`, `{"RepoTags":["","nginx:3","nginx:4"],"Id":"sha256:immutable"}`, "nginx:3", 200, 2, nil},
			{"untagged", `{"Image":"id"}`, `{"RepoTags":["<none>:<none>","nginx:3"],"Id":"sha256:immutable"}`, "nginx:3", 200, 2, nil},
			{"immutable-id", `{"Image":"id"}`, `{"RepoTags":[],"Id":"sha256:immutable"}`, "sha256:immutable", 200, 2, nil},
			{"unresolved", `{}`, "", "", 200, 1, ErrResponse},
			{"bad-json", `{broken`, "", "", 200, 1, ErrResponse},
			{"missing", `private-sentinel`, "", "", 404, 1, ErrMissing},
			{"forbidden", `private-sentinel`, "", "", 403, 1, ErrAuth},
			{"redirect", `private-sentinel`, "", "", 302, 1, ErrRequest},
		} {
			t.Run(kind+"/"+c.name, func(t *testing.T) {
				var calls atomic.Int32
				prefix := ""
				if kind == "podman" {
					prefix = "/v4.0.0/libpod"
				}
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.Method != "GET" || r.URL.RawQuery != "" {
						t.Error("unexpected request", r.Method, r.URL.RawQuery)
					}
					switch r.URL.Path {
					case prefix + "/containers/selected?ignored=value#fragment/json":
						w.Header().Set("Location", "/must-not-follow")
						w.WriteHeader(c.status)
						fmt.Fprint(w, c.container)
					case prefix + "/images/id/json":
						fmt.Fprint(w, c.image)
					default:
						t.Error("unexpected native route", r.URL.Path)
						http.NotFound(w, r)
					}
				}))
				defer server.Close()
				ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
				client, err := NewEngine(domain.Material{Kind: kind, Config: map[string]any{"socket": "tcp://" + server.Listener.Addr().String(), "tls_verify": true}, Secrets: map[string]any{"ca_cert": string(ca)}})
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				ref := map[string]any{"mode": "container", "container_id": "selected?ignored=value#fragment", "container_name": "not-selected"}
				got, err := client.ContainerImage(t.Context(), ref)
				if got != c.want || !errors.Is(err, c.err) || int(calls.Load()) != c.calls {
					t.Fatal(got, err, calls.Load())
				}
				if err != nil && strings.Contains(err.Error(), "private-sentinel") {
					t.Fatal("private upstream response leaked")
				}
				before := calls.Load()
				for _, invalid := range []map[string]any{{}, {"mode": "container"}, {"mode": "docker_compose", "container_id": "selected"}} {
					if _, err := client.ContainerImage(t.Context(), invalid); err != ErrResponse {
						t.Fatal(err)
					}
				}
				if calls.Load() != before {
					t.Fatal("invalid target made an upstream request")
				}
			})
		}
	}
}
