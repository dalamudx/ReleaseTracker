package runtimeprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"gopkg.in/yaml.v3"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReleasedStackPlan(t *testing.T) {
	p := os.Getenv("RT_STACK_PLAN")
	if p == "" {
		t.Skip("requires portainer-stack-plan oracle")
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Label, Raw string
		Targets    map[string]string
		Changed    []string
		Body       map[string]any
		Same       bool
	}
	if json.Unmarshal(b, &cases) != nil || len(cases) != 9 {
		t.Fatal("invalid oracle")
	}
	for _, v := range cases {
		t.Run(v.Label, func(t *testing.T) {
			plan, e := stackImages(v.Raw, v.Targets)
			if (v.Body == nil) != (e != nil) {
				t.Fatal("verdict", e)
			}
			if e != nil {
				return
			}
			var got map[string]any
			if yaml.Unmarshal([]byte(plan.patched), &got) != nil || !reflect.DeepEqual(got, v.Body) || (plan.patched == v.Raw) != v.Same || strings.Join(plan.changed, ",") != strings.Join(v.Changed, ",") {
				t.Fatal("incorrect service projection")
			}
			if strings.Contains(fmt.Sprintf("%#v", plan), "fixture-only") {
				t.Fatal("private compose logged")
			}
		})
	}
}
func TestBoundStackRead(t *testing.T) {
	for _, mode := range []string{"valid", "wrong-connection-endpoint", "other-stack-id", "other-stack-name", "git", "swarm", "invalid-env", "drift", "auth", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := count.Add(1)
				if r.Method != "GET" || r.Header.Get("X-API-Key") != "fixture" || r.URL.Query().Get("endpointId") != "4" {
					t.Error("unexpected request")
				}
				if mode == "auth" {
					w.WriteHeader(403)
					return
				}
				if mode == "redirect" {
					http.Redirect(w, r, "/forbidden", 302)
					return
				}
				switch r.URL.Path {
				case "/prefix/api/stacks/9":
					id, name, typ := 9, "fixture", 2
					if mode == "other-stack-id" {
						id++
					}
					if mode == "other-stack-name" {
						name = "other"
					}
					if mode == "swarm" {
						typ = 1
					}
					meta := map[string]any{"Id": id, "Name": name, "EndpointId": 4, "Type": typ, "Env": []any{map[string]string{"name": "TOKEN", "value": "fixture-secret"}}}
					if mode == "invalid-env" {
						meta["Env"] = "unreadable"
					}
					if mode == "git" {
						meta["GitConfig"] = map[string]string{"URL": "https://example.invalid/repo"}
					}
					if mode == "drift" && n == 3 {
						meta["UpdateDate"] = 20
					}
					json.NewEncoder(w).Encode(meta)
				case "/prefix/api/stacks/9/file":
					json.NewEncoder(w).Encode(map[string]any{"StackFileContent": "services: {web: {image: 'nginx:1'}}", "Version": 4})
				default:
					t.Error("unexpected route")
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			p, e := NewPortainer(runtimeconn.Material{Kind: "portainer", Config: map[string]any{"base_url": srv.URL + "/prefix", "endpoint_id": 4}, Secrets: map[string]any{"api_key": "fixture"}})
			if e != nil {
				t.Fatal(e)
			}
			defer p.Close()
			ref := StackRef{4, 9, "fixture"}
			if mode == "wrong-connection-endpoint" {
				ref.Endpoint = 3
			}
			plan, e := p.ReviewStackImages(context.Background(), ref, map[string]string{"web": "nginx:2"})
			if (e == nil) != (mode == "valid") {
				t.Fatal("verdict", e)
			}
			if mode == "valid" && (strings.Join(plan.ChangedServices(), ",") != "web" || count.Load() != 3 || len(plan.env) != 1) {
				t.Fatal("incomplete plan")
			}
			want := int32(1)
			switch mode {
			case "valid", "drift":
				want = 3
			case "wrong-connection-endpoint":
				want = 0
			}
			if count.Load() != want {
				t.Fatal("unexpected number of requests", count.Load())
			}
		})
	}
}
