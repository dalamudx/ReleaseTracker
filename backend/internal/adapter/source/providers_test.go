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

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
)

func TestProviderReleasedConversations(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/providers/release.json")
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
			// Two legacy conversations masked failed list requests as successful scans.
			wantFailure := c.Error != nil
			switch c.Kind + "/" + c.Scenario {
			case "gitlab/denied_fallback":
				c.Calls = c.Calls[:1]
				c.Rows, wantFailure = nil, true
			case "gitea/release":
				// The legacy target_commitish "abc" is not a full commit ID.
				c.Rows[0].Commit = nil
			case "gitea/failed_tags":
				c.Rows, wantFailure = nil, true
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
			if i != len(c.Calls) || (err != nil) != wantFailure || !reflect.DeepEqual(rows, c.Rows) {
				t.Fatalf("calls=%d error=%v rows=%+v want=%+v", i, err, rows, c.Rows)
			}
			i = 0
			input := uc.Input{Tracker: "demo", Source: s, Channels: []uc.Channel{{Name: "broken", Exclude: "[", Enabled: true}, {Name: "all", Enabled: true}}}
			out, e := ReleaseReader(wire)(t.Context(), input)
			if e != nil || i != len(c.Calls) || (out.Failure != nil) != wantFailure || len(out.Batch.Items) != len(c.Rows) || out.Batch.Filtered != len(c.Rows) {
				t.Fatalf("reader: %d calls, %v, %v", i, out, e)
			}
			if status := c.Calls[i-1].Status; wantFailure && status >= 400 {
				if out.Failure.Code != "upstream_http_"+strconv.Itoa(status) || out.Failure.Retryable != (status == 503) {
					t.Fatal(out.Failure)
				}
			}
			for i, r := range out.Batch.Items {
				if r.Channel == nil || *r.Channel != "all" || r.Tracker != input.Tracker || r.Kind != s.Kind || !reflect.DeepEqual(r.Release, c.Rows[i]) {
					t.Fatalf("reader item %d: %+v", i, r)
				}
			}
		})
	}
}

func TestSourceRedirectBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, location string
		enabled        bool
		wantCalls      int
	}{
		{"disabled with credentials", "/moved", false, 1},
		{"credentialed asset", "https://release-assets.githubusercontent.com/object", true, 1},
		{"loop", "/org/repo/releases/download/v1/item", true, 1},
		{"limit", "/next/", true, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := discovery.Source{Kind: "helm", AllowRedirects: tc.enabled, Credential: &discovery.Credential{Token: "fixture"}}
			calls := 0
			get, err := providerReader(t.Context(), s, "https://github.com", "", time.Second, testTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Host != "github.com" || req.Header.Get("Authorization") == "" {
					t.Fatal("unexpected request destination or credentials")
				}
				location := tc.location
				if location == "/next/" {
					location += strconv.Itoa(calls)
				}
				res := response(307, "")
				res.Header.Set("Location", location)
				return res, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = get("https://github.com/org/repo/releases/download/v1/item"); err == nil || calls != tc.wantCalls {
				t.Fatal(calls, err)
			}
		})
	}
}

func TestProviderRedirectAndPartialResult(t *testing.T) {
	for _, kind := range []string{"gitlab", "gitea", "helm"} {
		for _, location := range []string{"http://source.example/unsafe", "https://other.example/foreign", "https://source.example:444/foreign", "/ok"} {
			t.Run(kind+"/"+location, func(t *testing.T) {
				s := discovery.Source{Kind: kind, Repo: "team/demo", Project: "group/demo", Chart: "demo", Instance: "https://source.example", Limit: 1, AllowRedirects: true, Credential: &discovery.Credential{Token: "fixture"}}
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
	for _, kind := range []string{"gitlab", "gitea", "helm"} {
		s := discovery.Source{Kind: kind, Repo: "g/demo", Project: "g/demo", Chart: "demo", Limit: 2, FallbackTags: true}
		if kind == "helm" {
			s.Repo = "http://helm.example"
		}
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

func TestGiteaDepthBeforeFiltering(t *testing.T) {
	for _, match := range []string{"releases", "tags"} {
		t.Run(match, func(t *testing.T) {
			s := discovery.Source{Kind: "gitea", Repo: "team/demo", Limit: 51, FallbackTags: true}
			var calls []string
			wire := testTransport(func(r *http.Request) (*http.Response, error) {
				path := strings.TrimPrefix(r.URL.Path, "/api/v1/repos/team/demo/")
				page := r.URL.Query().Get("page")
				calls = append(calls, path+page)
				if r.URL.Query().Get("limit") != "50" || len(calls) > 4 {
					t.Fatal(r.URL, calls)
				}
				if page == "1" {
					const skip = `{"tag_name":"skip","name":"skip"}`
					return response(200, "["+strings.Repeat(skip+",", 49)+skip+"]"), nil
				}
				if path == "tags" {
					return response(200, `[{"name":"tags"},{"name":"outside"}]`), nil
				}
				return response(200, `[{"tag_name":"releases"},{"tag_name":"outside"}]`), nil
			})
			rows, err := FetchReleases(t.Context(), s, wire, func(r discovery.Release) bool { return r.Tag == match || r.Tag == "outside" })
			want := []string{"releases1", "releases2"}
			if match == "tags" {
				want = append(want, "tags1", "tags2")
			}
			if err != nil || !reflect.DeepEqual(calls, want) || len(rows) != 1 || rows[0].Tag != match {
				t.Fatal(calls, rows, err)
			}
		})
	}
}

func TestGiteaPageFailureDiscardsPartialResults(t *testing.T) {
	s := discovery.Source{Kind: "gitea", Repo: "team/demo", Limit: 100, FallbackTags: true}
	wire := testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("page") == "1" {
			return response(200, "["+strings.Repeat(`{"tag_name":"ok"},`, 49)+`{"tag_name":"ok"}]`), nil
		}
		return response(503, "{}"), nil
	})
	rows, err := FetchReleases(t.Context(), s, wire, stable)
	if err == nil || err.Error() != "upstream_http_503" || rows != nil {
		t.Fatal(len(rows), err)
	}
}

func TestGitLabChannelCompatibility(t *testing.T) {
	for _, typ := range []string{"", "release", "prerelease"} {
		s := discovery.Source{Kind: "gitlab", Project: "team/demo", Limit: 2, FallbackTags: true}
		read := ReleaseReader(testTransport(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/releases") {
				return response(200, `[{"tag_name":"v1-rc","commit":{"id":"abc"}}]`), nil
			}
			return response(200, `[{"name":"v2-rc"}]`), nil
		}))
		for _, version := range []string{"v1-rc", "v2-rc"} {
			in := uc.Input{Source: s, Channels: []uc.Channel{{Name: "beta", Type: typ, Include: version, Enabled: true}}}
			out, err := read(t.Context(), in)
			rows := out.Batch.Items
			want := 1
			if typ == "prerelease" {
				want = 0
			}
			if err != nil || out.Failure != nil || len(rows) != want || want == 1 && (rows[0].Release.Tag != version || rows[0].Release.Prerelease) {
				t.Fatal(typ, version, out, err)
			}
		}
	}
}

func TestProviderConfiguredTimeout(t *testing.T) {
	for _, kind := range []string{"github", "gitlab", "gitea", "helm"} {
		for _, seconds := range []int{2, 60} {
			t.Run(kind+"/"+strconv.Itoa(seconds), func(t *testing.T) {
				s := discovery.Source{Kind: kind, Project: "team/demo", Repo: "team/demo", Chart: "demo", Mode: "rest_first", Limit: 1, Timeout: time.Duration(seconds) * time.Second}
				if kind == "helm" {
					s.Repo = "https://chart.example"
				}
				start := time.Now()
				_, err := FetchReleases(t.Context(), s, testTransport(func(r *http.Request) (*http.Response, error) {
					deadline, ok := r.Context().Deadline()
					if !ok || deadline.Before(start.Add(s.Timeout)) || deadline.After(time.Now().Add(s.Timeout)) {
						t.Fatalf("unexpected deadline %v for %v", deadline, s.Timeout)
					}
					if kind == "helm" {
						return response(200, "entries: {}"), nil
					}
					return response(200, "[]"), nil
				}), stable)
				if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
