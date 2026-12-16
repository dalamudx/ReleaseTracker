package source

import (
	"net/http"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
)

func TestFetchDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		kind, mode string
		status     int
		body       string
		want       string
		code, msg  string
	}{
		{"github", "graphql_first", 200, `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository with the name 'cli/cli1'."}]}`, "github_repository_not_found", "NOT_FOUND", "Could not resolve to a Repository with the name 'cli/cli1'."},
		{"github", "graphql_first", 200, `{"errors":[{"type":"NOT_FOUND","path":["repository","refs",0],"message":"Missing reference"}]}`, "github_graphql_error", "NOT_FOUND", "Missing reference"},
		{"github", "graphql_first", 200, `{"errors":[{"type":"FORBIDDEN","message":"Not accessible by integration"}]}`, "github_access_denied", "FORBIDDEN", "Not accessible by integration"},
		{"github", "graphql_first", 200, `{"errors":[{"type":"RATE_LIMITED","message":"Request limit reached for fixture-value"}]}`, "github_rate_limited", "RATE_LIMITED", ""},
		{"github", "rest_first", 404, `{"message":"Not Found","documentation_url":"https://example.invalid/fixture-value"}`, "upstream_http_404", "", "Not Found"},
		{"gitlab", "", 404, `{"message":"404 Project Not Found"}`, "upstream_http_404", "", "404 Project Not Found"},
		{"gitea", "", 403, `{"message":"Permission denied"}`, "upstream_http_403", "", "Permission denied"},
		{"cnb", "", 401, `{"errcode":16,"errmsg":"Not logged in"}`, "upstream_http_401", "", "Not logged in"},
		{"helm", "", 503, `{"error":"Unavailable"}`, "upstream_http_503", "", "Unavailable"},
		{"container", "", 404, `{"errors":[{"code":"NAME_UNKNOWN","message":"repository not known to registry","detail":"fixture-value"}]}`, "registry_repository_not_found", "NAME_UNKNOWN", "repository not known to registry"},
		{"container", "", 401, `{"errors":[{"code":"UNAUTHORIZED","message":"Invalid fixture-value"}]}`, "registry_authentication_failed", "UNAUTHORIZED", ""},
	} {
		t.Run(tc.kind+"/"+tc.want, func(t *testing.T) {
			s := discovery.Source{Kind: tc.kind, Mode: tc.mode, Repo: "cli/cli1", Project: "cli/cli1", Image: "cli/cli1", Registry: "registry.example", Limit: 1, Credential: &discovery.Credential{Token: "fixture-value"}}
			if tc.kind == "helm" {
				s.Repo, s.Chart = "https://chart.example", "cli"
			}
			read := ReleaseReader(testTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/v2/" {
					return response(200, "{}"), nil
				}
				return response(tc.status, tc.body), nil
			}))
			out, err := read(t.Context(), uc.Input{Source: s})
			f := out.Failure
			want := discovery.UpstreamError{Status: tc.status, Code: tc.code, Message: tc.msg}
			if err != nil || f == nil || f.Code != tc.want || f.Retryable != (tc.status == 503) || f.Upstream == nil || *f.Upstream != want {
				t.Fatalf("failure=%+v error=%v, want %s %+v", f, err, tc.want, want)
			}
		})
	}
}

func TestResponseDiagnostic(t *testing.T) {
	for _, body := range []string{`{"message":"Bearer abc"}`, `{"message":"https://example.invalid?key=abc"}`, `{"message":"one\ntwo"}`, `{"message":"Cookie: sid=abc"}`, `{"message":"fixture-value"}`, `<html>error</html>`, strings.Repeat("x", 17000)} {
		r := response(403, body)
		r.Header.Set("Content-Type", "text/plain")
		if got := responseDiagnostic(r, "fixture-value"); got == nil || *got != (discovery.UpstreamError{Status: 403}) {
			t.Fatal("sensitive or unstructured content exposed")
		}
	}
}
