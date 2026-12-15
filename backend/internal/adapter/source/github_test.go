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
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}
func stable(r GitHubRelease) bool { return !r.Prerelease }

func TestGitHubReleasedConversations(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/github/release.json")
	if err != nil {
		t.Fatal(err)
	}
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
			g := GitHub{Repo: "example/demo", Mode: c.Mode}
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
