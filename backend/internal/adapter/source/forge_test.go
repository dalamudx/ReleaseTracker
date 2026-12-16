package source

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

func TestReleaseCommitIgnoresBranchNames(t *testing.T) {
	for _, branch := range []string{"main", "release/1.2", strings.Repeat("x", 40)} {
		if releaseCommit(&branch) != nil {
			t.Fatalf("treated branch %q as a commit", branch)
		}
	}
}

func TestForgeSources(t *testing.T) {
	for _, tc := range []struct {
		kind, repo, api, web, auth, releases, tags, tree, file string
	}{
		{"forgejo", "o/r", "https://codeberg.org/api/v1/repos/o/r", "https://codeberg.org/o/r", "token fixture", "/releases?limit=3&page=1", "/tags?limit=3&page=1", "/src/tag/", "/raw/"},
		{"gitee", "o/r", "https://gitee.com/api/v5/repos/o/r", "https://gitee.com/o/r", "Bearer fixture", "/releases?per_page=3&direction=desc&page=1", "/tags?per_page=3&sort=updated&direction=desc&page=1", "/tree/", "/contents/"},
		{"gitcode", "o/r", "https://api.gitcode.com/api/v5/repos/o/r", "https://gitcode.com/o/r", "Bearer fixture", "/releases?per_page=3&direction=desc&page=1", "/tags?per_page=3&page=1", "/tree/", "/contents/"},
		{"cnb", "o/sub/r", "https://api.cnb.cool/o/sub/r/-", "https://cnb.cool/o/sub/r/-", "Bearer fixture", "/releases?page_size=3&page=1", "/git/tags?page_size=3&page=1", "/tree/", "/git/contents/"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			s := discovery.Source{Kind: tc.kind, Repo: tc.repo, Key: "git", Limit: 3, Credential: &discovery.Credential{Token: "fixture"}}
			if tc.kind != "forgejo" {
				s.Instance = "https://ignored.invalid"
			}
			var calls []string
			wire := testTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != "GET" || req.Header.Get("Authorization") != tc.auth || !strings.HasPrefix(req.URL.String(), tc.api) {
					t.Fatal("unexpected request", req.URL)
				}
				path := strings.TrimPrefix(req.URL.String(), tc.api)
				calls = append(calls, path)
				switch path {
				case tc.releases:
					fields := `"target_commitish":"0123456789abcdef0123456789abcdef01234567","prerelease":true`
					switch tc.kind {
					case "gitcode":
						fields = `"target_commitish":"0123456789abcdef0123456789abcdef01234567","release_status":"pre"`
					case "cnb":
						fields = `"tag_commitish":"0123456789abcdef0123456789abcdef01234567","prerelease":true,"published_at":"2024-04-02T00:00:00Z"`
					case "forgejo":
						fields += `,"published_at":"2024-04-02T00:00:00Z"`
					}
					return response(200, `[{"draft":true},{"tag_name":"test/v2","name":"Title","body":"Notes","created_at":"2024-04-01T08:00:00+08:00",`+fields+`}]`), nil
				case tc.tags:
					switch tc.kind {
					case "forgejo":
						return response(200, `[{"name":"v1","commit":{"sha":"abc","created":"2024-04-01T00:00:00Z"}}]`), nil
					case "cnb":
						return response(200, `[{"name":"v1","commit":{"sha":"abc","commit":{"committer":{"date":"2024-04-01T00:00:00Z"}}}}]`), nil
					default:
						return response(200, `[{"name":"v1","commit":{"sha":"abc","date":"2024-03-31T00:00:00Z"},"tagger":{"date":"2024-04-01T00:00:00Z"}}]`), nil
					}
				case tc.file + "notes/a%20b.md?ref=test%2Fv2":
					if tc.kind == "forgejo" {
						return response(200, "changes"), nil
					}
					return response(200, `{"encoding":"base64","content":"Y2hhbmdlcw==","download_url":"https://ignored.invalid/"}`), nil
				default:
					t.Fatal(path)
					return nil, nil
				}
			})
			rows, err := FetchReleases(t.Context(), s, wire, func(r discovery.Release) bool { return r.Prerelease })
			if err != nil || len(rows) != 1 || len(calls) != 1 {
				t.Fatal(rows, err, calls)
			}
			r := rows[0]
			created := sourceDate("2024-04-01T00:00:00Z")
			link := tc.web + "/releases/tag/test%2Fv2"
			if tc.kind == "gitcode" {
				link = tc.web + "/releases/test%2Fv2"
			}
			if r.URL != link || r.Name != "Title" || r.Body == nil || *r.Body != "Notes" || r.Commit == nil || *r.Commit != "0123456789abcdef0123456789abcdef01234567" || r.SourceCreated == nil || !created.Equal(*r.SourceCreated) {
				t.Fatal(r)
			}
			if tc.kind == "gitee" || tc.kind == "gitcode" {
				if r.Published != nil || r.PublishedSource != nil {
					t.Fatal("creation is not publication", r)
				}
			} else if r.Published == nil || r.PublishedSource == nil || r.Published.Day() != 2 {
				t.Fatal(r)
			}
			s.Notes = discovery.NotesConfig{Source: "custom_changelog", SourceKey: s.Key, Path: "notes/a b.md", RefStrategy: "release_tag", Extraction: "whole_file"}
			warnings, err := ApplyReleaseNotes(t.Context(), s, rows, wire)
			if err != nil || len(warnings) != 0 || rows[0].Body == nil || *rows[0].Body != "changes" {
				t.Fatal(warnings, err, rows)
			}
			for _, only := range []bool{false, true} {
				calls = nil
				s.TagsOnly, s.FallbackTags = only, !only
				rows, err = FetchReleases(t.Context(), s, wire, stable)
				want := tc.tags
				if !only {
					want = tc.releases + "," + tc.tags
				}
				if err != nil || strings.Join(calls, ",") != want || len(rows) != 1 {
					t.Fatal(rows, err, calls)
				}
				r = rows[0]
				if r.URL != tc.web+tc.tree+"v1" || r.Published != nil || r.PublishedSource != nil || r.SourceCreated == nil || !r.SourceCreated.Equal(*created) || r.Commit == nil || *r.Commit != "abc" {
					t.Fatal(r)
				}
			}
		})
	}
}

func TestForgePagesAndTagsOnly(t *testing.T) {
	for _, kind := range []string{"gitlab", "gitea", "forgejo", "gitee", "gitcode", "cnb"} {
		t.Run(kind, func(t *testing.T) {
			limit, param := 100, "per_page"
			switch kind {
			case "gitea", "forgejo":
				limit, param = 50, "limit"
			case "cnb":
				param = "page_size"
			}
			s := discovery.Source{Kind: kind, Repo: "o/r", Project: "o/r", Limit: limit + 1, TagsOnly: true}
			calls := 0
			rows, err := FetchReleases(t.Context(), s, testTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if !strings.HasSuffix(req.URL.Path, "/tags") || req.URL.Query().Get(param) == "" {
					t.Fatal(req.URL)
				}
				if calls == 1 {
					return response(200, "["+strings.Repeat(`{"name":"v1"},`, limit-1)+`{"name":"v1"}]`), nil
				}
				if req.URL.Query().Get("page") != "2" {
					t.Fatal(req.URL)
				}
				return response(503, ""), nil
			}), stable)
			var failure *HTTPFailure
			if calls != 2 || rows != nil || !errors.As(err, &failure) || !failure.Retryable() {
				t.Fatal(calls, rows, err)
			}
		})
	}
}

func TestForgeFailureBoundaries(t *testing.T) {
	for _, kind := range []string{"forgejo", "gitee", "gitcode", "cnb"} {
		s := discovery.Source{Kind: kind, Repo: "o/r", Instance: "https://forge.example/sub", Limit: 2, FallbackTags: true, Credential: &discovery.Credential{Token: "fixture"}}
		for _, status := range []int{200, 302, 401} {
			calls := 0
			rows, err := FetchReleases(t.Context(), s, testTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if kind == "forgejo" && !strings.HasPrefix(req.URL.String(), s.Instance+"/api/v1/repos/") {
					t.Fatal(req.URL)
				}
				res := response(status, `{"message":"bad fixture"}`)
				res.Header.Set("Location", "https://other.invalid/")
				return res, nil
			}), stable)
			if rows != nil || err == nil || calls != 1 || strings.Contains(err.Error(), "fixture") {
				t.Fatal(kind, rows, err, calls)
			}
			if status == 401 && classifiedFailure(err).Upstream.Message != "" {
				t.Fatal("leaked token")
			}
		}
	}
}

func TestForgejoAnonymousHTTP(t *testing.T) {
	s := discovery.Source{Kind: "forgejo", Instance: "http://forge.example", Repo: "o/r", Limit: 1}
	calls := 0
	wire := testTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Scheme != "http" || req.Header.Get("Authorization") != "" {
			t.Fatal(req.URL)
		}
		return response(200, "[]"), nil
	})
	if _, err := FetchReleases(t.Context(), s, wire, stable); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	s.Credential = &discovery.Credential{Token: "fixture"}
	if _, err := FetchReleases(t.Context(), s, wire, stable); !errors.Is(err, errProviderURL) || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestForgeMalformedChangelog(t *testing.T) {
	s := discovery.Source{Kind: "cnb", Repo: "o/r", Notes: discovery.NotesConfig{Extraction: "whole_file"}}
	for _, body := range []string{`{"message":"denied"}`, `{"encoding":"base64","content":"broken!"}`} {
		_, err := fetchNotes(t.Context(), s, discovery.Release{}, testTransport(func(req *http.Request) (*http.Response, error) {
			return response(200, body), nil
		}))
		if !errors.Is(err, errProviderPayload) {
			t.Fatal(err)
		}
	}
}

func TestEnterpriseChangelog(t *testing.T) {
	s := discovery.Source{Kind: "github", Repo: "o/r", Instance: "https://enterprise.example:8443", Credential: &discovery.Credential{Token: "fixture"}, Notes: discovery.NotesConfig{Extraction: "whole_file"}}
	wire := testTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != s.Instance+"/api/v3/repos/o/r/contents/CHANGELOG.md" || req.Header.Get("Authorization") != "Bearer fixture" || req.Header.Get("Accept") != "application/vnd.github.raw+json" {
			t.Fatal(req.URL)
		}
		return response(200, "notes"), nil
	})
	text, err := fetchNotes(t.Context(), s, discovery.Release{}, wire)
	if err != nil || text != "notes" {
		t.Fatal(text, err)
	}
	s.Instance += "/path"
	if _, err := fetchNotes(t.Context(), s, discovery.Release{}, wire); !errors.Is(err, errProviderURL) {
		t.Fatal(err)
	}
}
