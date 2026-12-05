package runtimeprobe

import (
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type stackIdentityWire func(*http.Request) (*http.Response, error)

func (f stackIdentityWire) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestReleasedPortainerIdentity(t *testing.T) {
	p := os.Getenv("RT_PORTAINER_IDENTITY")
	if p == "" {
		t.Skip("requires portainer-identity oracle")
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Label                string
		Info, Version, Route json.RawMessage
		Identity             *string
	}
	if json.Unmarshal(b, &cases) != nil || len(cases) != 11 {
		t.Fatal("incomplete oracle")
	}
	for _, v := range cases {
		t.Run(v.Label, func(t *testing.T) {
			wire := stackIdentityWire(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" || r.URL.Host != "fixture.invalid" || r.Header.Get("X-API-Key") != "fixture" {
					return nil, fmt.Errorf("unexpected route")
				}
				var raw json.RawMessage
				code := 200
				switch r.URL.Path {
				case "/prefix/api/endpoints/4/docker/info":
					raw = v.Info
				case "/prefix/api/endpoints/4/docker/version":
					raw = v.Version
					if v.Label == "denied" {
						code = 403
					}
				case "/prefix/api/endpoints/4":
					raw = v.Route
				default:
					t.Fatal("unexpected path")
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(string(raw))), Header: http.Header{}}, nil
			})
			client, e := newPortainer(runtimeconn.Material{Kind: "portainer", Config: map[string]any{"base_url": "https://fixture.invalid/prefix", "endpoint_id": 4}, Secrets: map[string]any{"api_key": "fixture"}}, wire)
			if e != nil {
				t.Fatal(e)
			}
			defer client.Close()
			id, e := client.StackEngineIdentity(t.Context(), 4)
			if (v.Identity == nil) != (e != nil) || v.Identity != nil && id != *v.Identity {
				t.Fatal("identity differs from release", e)
			}
		})
	}
}
