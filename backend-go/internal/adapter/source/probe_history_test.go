package source

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReleasedProbePriority(t *testing.T) {
	var cases []struct {
		Label, Version, Digest string
		Observed               map[string]string
		Reset                  bool
		Priority               []string
	}
	b, e := os.ReadFile("../../../compat/registry/priority.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(b, &cases); e != nil || len(cases) != 6 {
		t.Fatal(e, len(cases))
	}
	var state *probeHistory
	for _, s := range cases {
		if s.Reset {
			state = &probeHistory{sources: map[int64]probeSelection{}}
		}
		in := uc.Input{ID: 71, ObservedAt: s.Observed, Channels: []uc.Channel{{Name: "stable", Include: `^latest$`, Enabled: true}, {Name: "beta", Include: `^\d+\.`, Enabled: true}}, History: []selection.Candidate{{Kind: "container", Digest: &s.Digest, Release: discovery.Release{Tag: s.Version, Version: s.Version, Commit: &s.Digest}}}}
		got, e := state.pending(in, compileProbeChannels(in))
		if e != nil || !slices.Equal(append([]string{"event"}, got...), s.Priority) {
			t.Fatal(s.Label, got, s.Priority, e)
		}
	}
}
func TestRegistryReaderFailedPage(t *testing.T) {
	in := uc.Input{Source: discovery.Source{Kind: "container", Image: "demo", Registry: "registry.invalid", Limit: 1}}
	read := ReleaseReader(testTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v2/" {
			return response(200, ""), nil
		}
		if req.URL.Query().Get("last") == "" {
			r := response(200, `{"tags":["1.0"]}`)
			r.Header.Set("Link", `<?last=1>; rel="next"`)
			return r, nil
		}
		r := response(503, "private error")
		r.Header.Set("Retry-After", "90")
		return r, nil
	}))
	out, e := read(t.Context(), in)
	if e != nil || out.Failure == nil || out.Failure.Code != "upstream_http_503" || !out.Failure.Retryable || out.Failure.RetryAfter != 90*time.Second || out.Batch.Listed != nil || len(out.Batch.Items) != 0 {
		t.Fatal(out, e)
	}
}
func TestRegistryReaderTagBoundDates(t *testing.T) {
	old := time.Now().UTC()
	sha := "sha256:" + strings.Repeat("a", 64)
	moved := "sha256:" + strings.Repeat("b", 64)
	in := uc.Input{Source: discovery.Source{Kind: "container", Image: "demo", Registry: "registry.invalid", Limit: 3}, Pointers: []uc.AliasPointer{{Tag: "stable", Digest: sha, Pushed: &old}, {Tag: "latest", Digest: sha}, {Tag: "main", Digest: moved, Pushed: &old}}, History: []selection.Candidate{{Digest: &sha, RegistryPushed: &old, Release: discovery.Release{Tag: "stable"}}}}
	read := ReleaseReader(testTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method == "HEAD" {
			r := response(200, "")
			r.Header.Set("Docker-Content-Digest", sha)
			return r, nil
		}
		if req.URL.Path == "/v2/" {
			return response(200, ""), nil
		}
		return response(200, `{"tags":["stable","latest","main"]}`), nil
	}))
	out, e := read(t.Context(), in)
	if e != nil || len(out.Batch.Items) != 3 {
		t.Fatal(out, e)
	}
	for _, c := range out.Batch.Items {
		if (c.RegistryPushed != nil) != (c.Tag == "stable") {
			t.Fatal(c.Tag, c.RegistryPushed)
		}
	}
}
