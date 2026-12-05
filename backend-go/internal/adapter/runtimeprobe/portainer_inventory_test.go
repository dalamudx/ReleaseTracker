package runtimeprobe

import (
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNativeStackInventory(t *testing.T) {
	id := strings.Repeat("a", 64)
	id2 := strings.Repeat("b", 64)
	image := "nginx:1"
	dg := "sha256:" + strings.Repeat("1", 64)
	for _, mode := range []string{"ready", "foreign-project", "other-service", "count", "wrong-image", "drift", "disappeared", "duplicate", "mixed-replicas", "health-drift", "incomplete-alias"} {
		t.Run(mode, func(t *testing.T) {
			var engine atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("X-API-Key") != "fixture" {
					t.Error("unexpected method or authentication")
				}
				path := r.URL.Path
				switch {
				case strings.HasSuffix(path, "/info"):
					uid := "engine"
					if engine.Add(1) == 2 && mode == "drift" {
						uid = "other"
					}
					json.NewEncoder(w).Encode(map[string]string{"ID": uid})
				case strings.HasSuffix(path, "/containers/json"):
					if r.URL.Query().Get("all") != "true" || r.URL.Query().Get("filters") != `{"label":["com.docker.compose.project=fixture"]}` {
						t.Error("unscoped inventory")
					}
					pair := id2
					if mode == "duplicate" {
						pair = id
					}
					ids := []map[string]string{{"Id": id}, {"Id": pair}}
					if mode == "count" {
						ids = ids[:1]
					}
					json.NewEncoder(w).Encode(ids)
				default:
					cid := id
					if strings.Contains(path, id2) {
						cid = id2
					}
					if mode == "disappeared" {
						w.WriteHeader(404)
						return
					}
					service, project, alias, digest := "web", "fixture", image, dg
					if mode == "foreign-project" {
						project = "other"
					}
					if mode == "other-service" {
						service = "untracked"
					}
					if mode == "wrong-image" {
						alias = "nginx:2"
					}
					if mode == "mixed-replicas" && cid == id2 {
						digest = "sha256:" + id2
					}
					if mode == "incomplete-alias" {
						digest = ""
					}
					test := []string{"NONE"}
					if mode == "health-drift" && cid == id2 {
						test = []string{"CMD", "true"}
					}
					json.NewEncoder(w).Encode(map[string]any{"Id": cid, "Image": digest, "Config": map[string]any{"Image": alias, "Labels": map[string]string{"com.docker.compose.project": project, "com.docker.compose.service": service}, "Healthcheck": map[string]any{"Test": test}}})
				}
			}))
			defer srv.Close()
			p, e := NewPortainer(runtimeconn.Material{Kind: "portainer", Config: map[string]any{"base_url": srv.URL, "endpoint_id": 1}, Secrets: map[string]any{"api_key": "fixture"}})
			if e != nil {
				t.Fatal(e)
			}
			defer p.Close()
			plan := StackReview{client: p, ref: StackRef{1, 2, "fixture"}, original: fmt.Sprintf("services: {web: {image: '%s', scale: 2}}", image)}
			ev, e := plan.CaptureNative(t.Context())
			if mode == "ready" {
				if e != nil || ev.Engine != "engine" || ev.Services["web"].ImageID != dg || ev.Services["web"].Replicas != 2 || ev.Services["web"].Healthcheck {
					t.Fatal("native capture", e)
				}
			} else if e == nil || ev.Engine != "" {
				t.Fatal("accepted incomplete native evidence")
			}
		})
	}
}
