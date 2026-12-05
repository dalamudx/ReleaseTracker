package runtimeprobe

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStackAlias(t *testing.T) {
	dg := "sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		label, alias, policy string
		ok                   bool
	}{{"private-repo", "host:5000/team/nginx:1", "missing", true}, {"alias-moved", "host:5000/team/nginx:1", "missing", false}, {"latest-implicit", "nginx", "missing", false}, {"latest-never", "nginx:latest", "never", true}, {"dot", "registry/../nginx:1", "never", false}, {"missing", "nginx:1", "never", false}, {"wrong-engine", "nginx:1", "never", false}} {
		t.Run(tc.label, func(t *testing.T) {
			var inspect atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.RawQuery != "" || r.Header.Get("X-API-Key") != "fixture" {
					t.Error("unexpected operation")
				}
				if r.URL.Path == "/api/endpoints/4/docker/info" {
					json.NewEncoder(w).Encode(map[string]string{"ID": "engine"})
					return
				}
				inspect.Add(1)
				if r.URL.Path != "/api/endpoints/4/docker/images/"+tc.alias+"/json" || strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") {
					t.Error("image inspect route mismatch")
				}
				switch tc.label {
				case "missing":
					w.WriteHeader(404)
				case "alias-moved":
					json.NewEncoder(w).Encode(map[string]string{"Id": "sha256:" + strings.Repeat("b", 64)})
				default:
					json.NewEncoder(w).Encode(map[string]string{"Id": dg})
				}
			}))
			defer srv.Close()
			p, e := NewPortainer(runtimeconn.Material{Kind: "portainer", Config: map[string]any{"base_url": srv.URL, "endpoint_id": 4}, Secrets: map[string]any{"api_key": "fixture"}})
			if e != nil {
				t.Fatal(e)
			}
			defer p.Close()
			s := StackReview{client: p, ref: StackRef{4, 7, "fixture"}, original: "services: {web: {image: '" + tc.alias + "', pull_policy: " + tc.policy + "}}"}
			ev := StackEvidence{1, "engine", map[string]StackServiceEvidence{"web": {Image: tc.alias, Replicas: 1, ImageID: dg}}}
			if tc.label == "wrong-engine" {
				ev.Engine = "other"
			}
			e = s.VerifyLocalImages(t.Context(), ev)
			if (e == nil) != tc.ok {
				t.Fatal(e)
			}
			if (tc.label == "wrong-engine" || tc.label == "dot" || tc.label == "latest-implicit") && inspect.Load() != 0 {
				t.Fatal("inspect after rejected preflight")
			}
		})
	}
}
