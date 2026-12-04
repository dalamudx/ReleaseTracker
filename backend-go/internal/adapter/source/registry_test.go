package source

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
)

func TestRegistryReleasedConversations(t *testing.T) {
	raw, err := os.ReadFile("../../../compat/registry/release.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Provider, Host, Image, Scenario, Error string
		Row                                    struct {
			Tag        string     `json:"tag_name"`
			Digest     string     `json:"commit_sha"`
			Registered *time.Time `json:"registry_created_at"`
			Pushed     *time.Time `json:"registry_pushed_at"`
			Modified   *time.Time `json:"registry_modified_at"`
			Published  *time.Time `json:"published_at"`
		}
		Calls []struct {
			Method, URL, Auth string
			Status            int
			Headers           map[string]string
			Body              json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) != 10 {
		t.Fatal(err, len(cases))
	}
	for _, c := range cases {
		t.Run(c.Provider+"/"+c.Scenario, func(t *testing.T) {
			cred := &discovery.Credential{Username: "fixture", Password: "example"}
			if c.Provider == "github" {
				cred.Password = "ghp_example"
			}
			i := 0
			s, err := OpenRegistry(discovery.Source{Kind: "container", Registry: c.Host, Image: c.Image, Credential: cred, CredentialName: "fixture"}, testTransport(func(req *http.Request) (*http.Response, error) {
				if i >= len(c.Calls) {
					t.Fatalf("unexpected request %s", req.URL.Path)
				}
				call := c.Calls[i]
				i++
				auth := map[string]string{"none": "", "configured": registryHeader(registryToken(cred)), "exchanged": "Bearer exchanged", "github": "Bearer ghp_example"}[call.Auth]
				if req.Method != call.Method || req.URL.String() != call.URL || req.Header.Get("Authorization") != auth {
					t.Fatalf("request %d: got %s %s want %s %s (auth matches: %v)", i, req.Method, req.URL, call.Method, call.URL, req.Header.Get("Authorization") == auth)
				}
				res := response(call.Status, string(call.Body))
				for k, v := range call.Headers {
					res.Header.Set(k, v)
				}
				return res, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			tags, err := s.Tags(t.Context())
			if c.Error != "" {
				if err == nil || err.Error() != c.Error || tags != nil || i != len(c.Calls) {
					t.Fatal(tags, err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(tags, []string{c.Row.Tag}) {
				t.Fatal(tags, err)
			}
			v, err := s.Resolve(t.Context(), tags[0])
			if err != nil {
				t.Fatal(err)
			}
			rows := []RegistryObservation{v}
			if err := s.Enrich(t.Context(), rows, nil); err != nil {
				t.Fatal(err)
			}
			want := RegistryObservation{Tag: c.Row.Tag, Digest: c.Row.Digest, Modified: c.Row.Modified, Pushed: c.Row.Pushed, Registered: c.Row.Registered}
			if i != len(c.Calls) || !reflect.DeepEqual(rows[0], want) || c.Row.Published != nil {
				t.Fatalf("calls=%d got %+v want %+v", i, rows[0], want)
			}
		})
	}
}

func TestRegistryBoundaries(t *testing.T) {
	for _, c := range []struct {
		name, location, link string
		allow                bool
		want                 string
	}{
		{"disabled", "/next", "", false, "registry_redirect_rejected"}, {"cross-site", "https://other.invalid/next", "", true, "registry_url_rejected"}, {"downgrade", "http://registry.example/next", "", true, "registry_url_rejected"}, {"blob", "/v2/demo/blobs/sha256:dead", "", true, "registry_url_rejected"}, {"loop", "/v2/demo/tags/list?n=1000", "", true, "registry_redirect_limit"}, {"next-host", "", "<https://other.invalid/page>; rel=\"next\"", true, "registry_url_rejected"}, {"next-loop", "", "<?n=1000>; rel=\"next\"", true, "registry_pagination_limit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := OpenRegistry(discovery.Source{Kind: "container", Registry: "registry.example", Image: "demo", Credential: &discovery.Credential{Token: "secret"}, AllowRedirects: c.allow}, testTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "registry.example" {
					t.Fatal("external destination")
				}
				switch req.URL.Path {
				case "/v2/":
					return response(200, "{}"), nil
				case "/v2/demo/tags/list":
					if c.location != "" {
						v := response(302, "")
						v.Header.Set("Location", c.location)
						return v, nil
					}
					v := response(200, `{"tags":["partial"]}`)
					v.Header.Set("Link", c.link)
					return v, nil
				default:
					t.Fatal("unapproved request", req.URL.Path)
					return nil, nil
				}
			}))
			if err != nil {
				t.Fatal(err)
			}
			tags, err := s.Tags(t.Context())
			if err == nil || err.Error() != c.want || tags != nil {
				t.Fatal(tags, err)
			}
		})
	}
	if _, err := OpenRegistry(discovery.Source{Kind: "container", Image: "demo", CredentialName: "missing"}, nil); err == nil || err.Error() != "registry_authentication_failed" {
		t.Fatal("missing credential silently became anonymous")
	}
}

func TestRegistryMetadataBudgetAndHistory(t *testing.T) {
	old := time.Unix(1, 0).UTC()
	digest := "sha256:" + strings.Repeat("a", 64)
	newDigest := "sha256:" + strings.Repeat("b", 64)
	calls := 0
	s, _ := OpenRegistry(discovery.Source{Kind: "container", Registry: "docker.io", Image: "fixture/demo", Credential: &discovery.Credential{Token: "private"}, AllowRedirects: true}, testTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Header.Get("Authorization") != "" || req.URL.Host != "hub.docker.com" {
			t.Fatal("incorrect provider credential routing")
		}
		if !strings.HasPrefix(req.URL.Path, "/next/") {
			res := response(302, "")
			res.Header.Set("Location", "/next/"+strconv.Itoa(calls))
			return res, nil
		}
		return response(200, `{"name":"wrong","tag_last_pushed":"2025-01-01T00:00:00Z"}`), nil
	}))
	prev := map[string]RegistryObservation{}
	rows := make([]RegistryObservation, 12)
	for i := range rows {
		tag := strconv.Itoa(i)
		rows[i] = RegistryObservation{Tag: tag, Digest: digest}
		prev[tag] = RegistryObservation{Tag: tag, Digest: digest, Pushed: &old}
	}
	rows[1].Digest = newDigest
	if err := s.Enrich(t.Context(), rows, prev); err != nil || calls != 10 || rows[0].Pushed != &old || rows[1].Pushed != nil || rows[1].Registered != nil || rows[1].Modified != nil {
		t.Fatal(calls, rows, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Enrich(ctx, rows, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
