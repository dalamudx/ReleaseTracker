package source

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestReleasedProbeWindows(t *testing.T) {
	var cases []struct {
		Name                            string
		Tags, Priority, Missing, Probes []string
		Limit                           int
		Channels                        []struct {
			Name, Type string
			Include    string `json:"include_pattern"`
			Enabled    bool
		}
		Observed map[string]string
		Pointers []uc.AliasPointer
	}
	b, e := os.ReadFile("../../../compat/registry/windows.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(b, &cases); e != nil || len(cases) != 12 {
		t.Fatal(len(cases), e)
	}
	for _, s := range cases {
		t.Run(s.Name, func(t *testing.T) {
			in := uc.Input{Tracker: "fixture", Source: discovery.Source{Kind: "container", Registry: "registry.invalid", Image: "org/demo", Limit: s.Limit}, PriorityAliases: s.Priority, ObservedAt: s.Observed, Pointers: s.Pointers}
			for _, c := range s.Channels {
				in.Channels = append(in.Channels, uc.Channel{Name: c.Name, Type: c.Type, Include: c.Include, Enabled: c.Enabled})
			}
			var seen []string
			wire := testTransport(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.URL.Path == "/v2/":
					return response(200, ""), nil
				case req.URL.Path == "/v2/org/demo/tags/list":
					raw, _ := json.Marshal(map[string]any{"tags": s.Tags})
					return response(200, string(raw)), nil
				case req.Method == "HEAD" && strings.HasPrefix(req.URL.Path, "/v2/org/demo/manifests/"):
					tag := strings.TrimPrefix(req.URL.Path, "/v2/org/demo/manifests/")
					seen = append(seen, tag)
					if slices.Contains(s.Missing, tag) {
						return response(404, ""), nil
					}
					r := response(200, "")
					r.Header.Set("Docker-Content-Digest", "sha256:"+strings.Repeat("b", 64))
					return r, nil
				default:
					t.Fatalf("unexpected request %s %s", req.Method, req.URL)
					return nil, nil
				}
			})
			out, e := ReleaseReader(wire)(t.Context(), in)
			if e != nil || out.Failure != nil || !slices.Equal(seen, s.Probes) || out.Batch.Listed == nil || !slices.Equal(out.Batch.Listed, s.Tags) || out.Batch.Filtered != len(seen) {
				t.Fatalf("got %v (%v/%v), want %v; inventory %v", seen, e, out.Failure, s.Probes, out.Batch.Listed)
			}
			for i, c := range out.Batch.Items {
				if c.Tag != seen[i] || slices.Contains(s.Missing, c.Tag) != (c.Confirmed != nil && !*c.Confirmed && c.Commit == nil) {
					t.Fatal(c)
				}
			}
		})
	}
}
