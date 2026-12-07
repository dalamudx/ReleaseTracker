package runtimeprobe

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStackMutationFence(t *testing.T) {
	for _, mode := range []string{"refused", "drift", "lost-reply", "ack-without-convergence", "list-404", "inspect-404", "restore"} {
		t.Run(mode, func(t *testing.T) {
			var writes atomic.Int32
			var drift, missing atomic.Bool
			id := strings.Repeat("a", 64)
			dg := "sha256:" + strings.Repeat("1", 64)
			raw := "services: {web: {image: 'nginx:1'}}"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-API-Key") != "fixture" {
					t.Error("auth missing")
				}
				switch {
				case r.Method == "PUT":
					writes.Add(1)
					var payload map[string]any
					pull := mode != "restore"
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["repullImageAndRedeploy"] != pull || payload["pullImage"] != pull {
						t.Error("missing full-stack repull policy")
					}
					if mode == "lost-reply" {
						w.WriteHeader(503)
					} else {
						w.WriteHeader(200)
					}
				case strings.HasSuffix(r.URL.Path, "/images/nginx:1/json"):
					json.NewEncoder(w).Encode(map[string]string{"Id": dg})
				case r.URL.Path == "/api/stacks/2":
					json.NewEncoder(w).Encode(map[string]any{"Id": 2, "EndpointId": 1, "Type": 2, "Name": "demo"})
				case strings.HasSuffix(r.URL.Path, "/file"):
					value := raw
					if drift.Load() {
						value += "\n# drift"
					}
					json.NewEncoder(w).Encode(map[string]string{"StackFileContent": value})
				case strings.HasSuffix(r.URL.Path, "/info"):
					json.NewEncoder(w).Encode(map[string]string{"ID": "engine"})
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					if missing.Load() && mode == "list-404" {
						w.WriteHeader(404)
						return
					}
					json.NewEncoder(w).Encode([]map[string]string{{"Id": id}})
				case strings.HasSuffix(r.URL.Path, "/"+id+"/json"):
					if missing.Load() && mode == "inspect-404" {
						w.WriteHeader(404)
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"Id": id, "Image": dg, "Config": map[string]any{"Image": "nginx:1", "Labels": map[string]string{"com.docker.compose.project": "demo", "com.docker.compose.service": "web"}}, "State": map[string]any{"Running": true, "Status": "running"}, "RestartCount": 0})
				default:
					t.Error("unexpected route")
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			p, e := NewPortainer(runtimeconn.Material{Kind: "portainer", Config: map[string]any{"base_url": srv.URL, "endpoint_id": 1}, Secrets: map[string]any{"api_key": "fixture"}})
			if e != nil {
				t.Fatal(e)
			}
			defer p.Close()
			ctx := t.Context()
			plan, e := p.ReviewStackImages(ctx, StackRef{1, 2, "demo"}, map[string]string{"web": "nginx:2"})
			if e != nil {
				t.Fatal(e)
			}
			base, e := plan.CaptureNative(ctx)
			if e != nil {
				t.Fatal(e)
			}
			if mode == "restore" {
				wire, err := plan.snapshotBytes(base)
				if err != nil {
					t.Fatal(err)
				}
				err = plan.RestoreSnapshot(ctx, wire, []string{"web"}, base, func(context.Context) error { return nil })
				if err != nil || writes.Load() != 1 {
					t.Fatal("full Stack restore", err)
				}
				return
			}
			if mode == "drift" {
				drift.Store(true)
			}
			denied := errors.New("approval changed")
			gate := 0
			e = plan.SubmitImages(ctx, base, func(context.Context) error {
				gate++
				if mode == "refused" {
					return denied
				}
				return nil
			})
			switch mode {
			case "refused":
				if e != denied || gate != 1 || writes.Load() != 0 {
					t.Fatal("refusal ignored")
				}
			case "drift":
				if e != ErrWorkloadChanged || gate != 0 || writes.Load() != 0 {
					t.Fatal("outdated plan written")
				}
			case "lost-reply":
				if e != ErrSubmissionUnknown || writes.Load() != 1 {
					t.Fatal("write replayed after 503")
				}
			default:
				if e != nil || writes.Load() != 1 || gate != 1 {
					t.Fatal("write", e)
				}
				missing.Store(true)
				want := StackEvidence{1, "engine", map[string]StackServiceEvidence{"web": {Image: "nginx:2", ImageID: "sha256:" + strings.Repeat("2", 64), Replicas: 1}}}
				bounded, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
				defer cancel()
				e = plan.WaitNative(bounded, want)
				if mode == "list-404" && e != ErrMissing || mode != "list-404" && !errors.Is(e, context.DeadlineExceeded) || writes.Load() != 1 {
					t.Fatal("incorrect convergence or repeated PUT", e)
				}
			}
		})
	}
}
