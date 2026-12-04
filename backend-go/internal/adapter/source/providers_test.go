package source

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"reflect"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
)

func TestProviderReleasedConversations(t *testing.T) {
	raw, err := os.ReadFile("../../../compat/providers/release.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Kind, Scenario string
		Auth, Fallback bool
		Calls          []struct {
			Method, URL, Body string
			Status            int
		}
		Error *string
		Rows  []discovery.Release
	}
	if err = json.Unmarshal(raw, &cases); err != nil || len(cases) != 18 {
		t.Fatal(len(cases), err)
	}
	for _, c := range cases {
		t.Run(c.Kind+"/"+c.Scenario, func(t *testing.T) {
			s := discovery.Source{Kind: c.Kind, Instance: "https://source.example/sub", Repo: "team/demo", Project: "group/sub/demo", Chart: "demo", Limit: 1, FallbackTags: c.Fallback}
			if c.Kind == "helm" {
				s.Repo = s.Instance
			}
			if c.Auth {
				s.Credential = &discovery.Credential{Token: "fixture"}
			}
			i := 0
			wire := testTransport(func(req *http.Request) (*http.Response, error) {
				if i >= len(c.Calls) {
					t.Fatal("unexpected request", i)
				}
				v := c.Calls[i]
				i++
				var auth, private string
				if c.Auth {
					switch c.Kind {
					case "gitlab":
						private = "fixture"
					case "gitea":
						auth = "token fixture"
					case "helm":
						auth = "Bearer fixture"
					}
				}
				if req.Method != v.Method || req.URL.String() != v.URL || req.Header.Get("Authorization") != auth || req.Header.Get("PRIVATE-TOKEN") != private {
					t.Fatalf("request %d mismatch: %s %s", i, req.Method, req.URL.EscapedPath())
				}
				return response(v.Status, v.Body), nil
			})
			rows, err := FetchReleases(t.Context(), s, wire, func(discovery.Release) bool { return true })
			if i != len(c.Calls) || (err != nil) != (c.Error != nil) || !reflect.DeepEqual(rows, c.Rows) {
				t.Fatalf("calls=%d error=%v rows=%+v want=%+v", i, err, rows, c.Rows)
			}
			i = 0
			input := uc.Input{Tracker: "demo", Source: s, Channels: []uc.Channel{{Name: "broken", Exclude: "[", Enabled: true}, {Name: "all", Enabled: true}}}
			out, e := ReleaseReader(wire)(t.Context(), input)
			if e != nil || i != len(c.Calls) || (out.Failure != nil) != (c.Error != nil) || len(out.Batch.Items) != len(c.Rows) || out.Batch.Filtered != len(c.Rows) {
				t.Fatalf("reader: %d calls, %v, %v", i, out, e)
			}
			for i, r := range out.Batch.Items {
				if r.Channel == nil || *r.Channel != "all" || r.Tracker != input.Tracker || r.Kind != s.Kind || !reflect.DeepEqual(r.Release, c.Rows[i]) {
					t.Fatalf("reader item %d: %+v", i, r)
				}
			}
		})
	}
}

func TestProviderRedirectAndPartialResult(t *testing.T) {
	for _, kind := range []string{"gitlab", "gitea", "helm"} {
		for _, location := range []string{"http://source.example/unsafe", "https://other.example/foreign", "https://source.example:444/foreign", "/ok"} {
			t.Run(kind+"/"+location, func(t *testing.T) {
				s := discovery.Source{Kind: kind, Repo: "team/demo", Project: "group/demo", Chart: "demo", Instance: "https://source.example", Limit: 1, Credential: &discovery.Credential{Token: "fixture"}}
				if kind == "helm" {
					s.Repo = s.Instance
				}
				i := 0
				_, err := FetchReleases(t.Context(), s, testTransport(func(req *http.Request) (*http.Response, error) {
					i++
					if i == 1 {
						r := response(302, "")
						r.Header.Set("Location", location)
						return r, nil
					}
					if location != "/ok" || req.URL.Path != "/ok" || req.Header.Get("Authorization") == "" && req.Header.Get("PRIVATE-TOKEN") == "" {
						t.Fatal("unexpected redirect")
					}
					if kind == "helm" {
						return response(200, "entries: {}"), nil
					}
					return response(200, "[]"), nil
				}), func(discovery.Release) bool { return true })
				if location == "/ok" {
					if i != 2 || err != nil {
						t.Fatal(i, err)
					}
				} else if i != 1 || err == nil {
					t.Fatal(i, err)
				}
			})
		}
	}
	for _, kind := range []string{"gitlab", "helm"} {
		s := discovery.Source{Kind: kind, Repo: "http://helm.example", Project: "g/demo", Chart: "demo", Limit: 2, FallbackTags: true}
		rows, err := FetchReleases(t.Context(), s, testTransport(func(req *http.Request) (*http.Response, error) {
			if kind == "helm" {
				return response(200, "entries: {demo: [{version: '1.0'}, {version: []}]}"), nil
			}
			return response(200, `[{"tag_name":"v1.0","commit":{"id":"abc"}},{"name":"missing tag"}]`), nil
		}), func(discovery.Release) bool { return true })
		if !errors.Is(err, errProviderPayload) || rows != nil {
			t.Fatal("accepted incomplete result", kind, rows, err)
		}
	}
}

func TestProviderCancellationCannotBecomeEmptySuccess(t *testing.T) {
	s := discovery.Source{Kind: "gitea", Repo: "group/demo", FallbackTags: true, Limit: 1}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	i := 0
	rows, err := FetchReleases(ctx, s, testTransport(func(*http.Request) (*http.Response, error) {
		i++
		if i == 1 {
			return response(200, "[]"), nil
		}
		cancel()
		return nil, ctx.Err()
	}), func(discovery.Release) bool { return true })
	if !errors.Is(err, context.Canceled) || rows != nil {
		t.Fatal(rows, err)
	}
}
