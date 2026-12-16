package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}
func stable(r GitHubRelease) bool { return !r.Prerelease }

func TestGitHubSourceRedirectSetting(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		s := discovery.Source{Kind: "github", Repo: "org/demo", Mode: "rest_first", Limit: 1, AllowRedirects: enabled}
		calls := 0
		_, err := FetchGitHub(t.Context(), s, testTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.Path == "/moved" {
				return response(200, "[]"), nil
			}
			res := response(301, "")
			res.Header.Set("Location", "/moved")
			return res, nil
		}), stable)
		if (err == nil) != enabled || (calls == 2) != enabled {
			t.Fatal(enabled, calls, err)
		}
	}
}

func TestGitHubReleasedConversations(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/github/release.json")
	if err != nil {
		t.Fatal(err)
	}
	testGitHubConversations(t, "", raw)
	t.Run("enterprise", func(t *testing.T) {
		const web = "https://git.example:8443"
		enterprise := strings.NewReplacer(
			"https://api.github.com/graphql", web+"/api/graphql",
			"https://api.github.com", web+"/api/v3",
			"https://github.com", web,
		).Replace(string(raw))
		testGitHubConversations(t, web, []byte(enterprise))
	})
}

func testGitHubConversations(t *testing.T, instance string, raw []byte) {
	var cases []struct {
		Mode, Scenario string
		Auth, Fallback bool
		Rows           []GitHubRelease
		Calls          []struct {
			Method, URL string
			Status      int
			Response    json.RawMessage
			Variables   map[string]any
		}
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) != 9 {
		t.Fatal(err, len(cases))
	}
	for _, c := range cases {
		t.Run(c.Mode+"/"+c.Scenario, func(t *testing.T) {
			i := 0
			g := GitHub{Repo: "example/demo", Mode: c.Mode, Instance: instance}
			if c.Auth {
				g.Token = "fixture"
			}
			g.Transport = testTransport(func(req *http.Request) (*http.Response, error) {
				if i == len(c.Calls) {
					t.Fatalf("unexpected HTTP request %s", req.URL.Path)
				}
				call := c.Calls[i]
				i++
				auth := ""
				if c.Auth {
					auth = "Bearer fixture"
				}
				if req.URL.String() != call.URL || req.Method != call.Method || req.Header.Get("Authorization") != auth || req.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
					t.Fatalf("request mismatch at %d", i)
				}
				if call.Method == "POST" {
					var graph struct {
						Query     string
						Variables map[string]any
					}
					if err := json.NewDecoder(req.Body).Decode(&graph); err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(graph.Variables, call.Variables) || (strings.Contains(graph.Query, "releases(first:") != bytes.Contains(call.Response, []byte(`"releases"`))) {
						t.Fatalf("GraphQL operation mismatch at %d", i)
					}
				}
				return response(call.Status, string(call.Response)), nil
			})
			got, err := g.Fetch(t.Context(), 10, c.Fallback, stable)
			if err != nil || i != len(c.Calls) || !reflect.DeepEqual(got, c.Rows) {
				a, _ := json.Marshal(got)
				b, _ := json.Marshal(c.Rows)
				t.Fatalf("%v calls=%d\n got %s\nwant %s", err, i, a, b)
			}
		})
	}
}

func TestGitHubFailureBoundaries(t *testing.T) {
	for _, c := range []struct {
		mode, token          string
		status               int
		body, location, want string
	}{
		{"graphql_first", "", 200, "", "", "github_token_required"},
		{"graphql_first", "fixture", 200, `{"errors":[{"message":"private-value"}]}`, "", "github_graphql_error"},
		{"rest_first", "fixture", 403, "private-value", "", "upstream_http_403"},
		{"rest_first", "fixture", 200, "private-value", "", "github_invalid_response"},
		{"rest_first", "fixture", 200, `[{"tag_name":"v1","html_url":"https://foreign.example/v1"}]`, "", "github_invalid_response"},
		{"graphql_first", "fixture", 200, `{"data":{"repository":{"releases":{"nodes":[{"tagName":"v1","url":"https://foreign.example/v1"}]}}}}`, "", "github_invalid_response"},
		{"rest_first", "fixture", 302, "", "https://unrelated.invalid/private-value", "upstream_http_302"},
	} {
		count := 0
		g := GitHub{Repo: "example/demo", Mode: c.mode, Token: c.token, Transport: testTransport(func(r *http.Request) (*http.Response, error) {
			count++
			if count > 1 || r.URL.Host != "api.github.com" {
				t.Fatal("unexpected destination")
			}
			v := response(c.status, c.body)
			v.Header.Set("Location", c.location)
			return v, nil
		})}
		_, err := g.Fetch(t.Context(), 1, true, stable)
		if err == nil || err.Error() != c.want || (count == 0) != (c.token == "") {
			t.Fatal(err, count)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	g := GitHub{Repo: "example/demo", Mode: "rest_first", Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "/commits/") {
			cancel()
			return nil, context.Canceled
		}
		return response(200, `[{"tag_name":"v1","html_url":"https://github.com/example/demo/releases/v1"}]`), nil
	})}
	if _, err := g.Fetch(ctx, 1, false, stable); !errors.Is(err, context.Canceled) {
		t.Fatalf("optional commit lookup swallowed cancellation: %v", err)
	}
}

func TestGitHubGraphRequiresExplicitLists(t *testing.T) {
	for _, tags := range []bool{false, true} {
		calls := 0
		g := GitHub{Repo: "example/demo", Mode: "graphql_first", Token: "fixture", Transport: testTransport(func(*http.Request) (*http.Response, error) {
			calls++
			if tags && calls == 1 {
				return response(200, `{"data":{"repository":{"releases":{"nodes":[]}}}}`), nil
			}
			return response(200, `{"data":{"repository":{"releases":null,"refs":{"nodes":null}}}}`), nil
		})}
		rows, err := g.Fetch(t.Context(), 1, true, stable)
		if !errors.Is(err, errGitHubPayload) || rows != nil || !tags && calls != 1 {
			t.Fatalf("tags=%v calls=%d rows=%v error=%v", tags, calls, rows, err)
		}
	}
}

func TestGitHubTagsOnly(t *testing.T) {
	for _, mode := range []string{"rest_first", "graphql_first"} {
		t.Run(mode, func(t *testing.T) {
			const web = "https://git.example:8443"
			s := discovery.Source{Kind: "github", Repo: "org/demo", Instance: web, Mode: mode, TagsOnly: true, Limit: 1, Credential: &discovery.Credential{Token: "fixture"}}
			calls := 0
			wire := testTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get("Authorization") != "Bearer fixture" {
					t.Fatal("missing GitHub authentication")
				}
				if mode == "rest_first" {
					if r.Method != "GET" || r.URL.String() != web+"/api/v3/repos/org/demo/tags?per_page=1" {
						t.Fatal(r.Method, r.URL)
					}
					return response(200, `[{"name":"test/v1","commit":{"sha":"abc"}}]`), nil
				}
				var graph struct{ Query string }
				if r.Method != "POST" || r.URL.String() != web+"/api/graphql" || json.NewDecoder(r.Body).Decode(&graph) != nil || graph.Query != tagsQuery {
					t.Fatal(r.Method, r.URL, graph.Query)
				}
				return response(200, `{"data":{"repository":{"refs":{"nodes":[{"name":"test/v1","target":{"__typename":"Commit","oid":"abc"}}]}}}}`), nil
			})
			rows, err := FetchGitHub(t.Context(), s, wire, stable)
			if err != nil || calls != 1 || len(rows) != 1 || rows[0].Tag != "test/v1" || rows[0].URL != web+"/org/demo/releases/tag/test%2Fv1" || rows[0].Commit == nil || *rows[0].Commit != "abc" {
				t.Fatal(err, calls, rows)
			}
		})
	}
}

func TestGitHubOrigins(t *testing.T) {
	for _, instance := range []string{"", "https://github.com", "https://GITHUB.com:443/"} {
		api, web, err := githubEndpoints(instance)
		if err != nil || api != "https://api.github.com" || web != "https://github.com" {
			t.Fatal(instance, api, web, err)
		}
	}
	for _, instance := range []string{"http://git.example", "https://user@git.example", "https://git.example/sub", "https://git.example?x", "https://git.example#x"} {
		if _, _, err := githubEndpoints(instance); !errors.Is(err, errProviderURL) {
			t.Fatal(instance, err)
		}
	}
	for _, foreign := range []string{"https://api.github.com", "https://git.example", "http://git.example:8443", "https://user@git.example:8443"} {
		g := GitHub{Instance: "https://git.example:8443", Repo: "org/demo", Mode: "rest_first", Token: "fixture", TagsOnly: true}
		g.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != g.Instance+"/api/v3/repos/org/demo/tags?per_page=1" {
				t.Fatal("unexpected destination", r.URL)
			}
			return response(200, `[{"name":"v1","commit":{"sha":"abc","url":"`+foreign+`/commits/abc"}}]`), nil
		})
		rows, err := g.Fetch(t.Context(), 1, false, stable)
		if err != nil || len(rows) != 1 || rows[0].Commit == nil || *rows[0].Commit != "abc" {
			t.Fatal(err, rows)
		}
		calls := 0
		g.Transport = testTransport(func(*http.Request) (*http.Response, error) {
			calls++
			v := response(302, "")
			v.Header.Set("Location", foreign+"/tags")
			return v, nil
		})
		if _, err := g.Fetch(t.Context(), 1, false, stable); err == nil || calls != 1 {
			t.Fatal(foreign, err, calls)
		}
	}
}
