package source

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

func TestRegistryRefreshAndMovedTag(t *testing.T) {
	exchanges, heads := 0, 0
	tag := "stable"
	a := "sha256:" + strings.Repeat("a", 64)
	b := "sha256:" + strings.Repeat("b", 64)
	scan, err := OpenRegistry(discovery.Source{Kind: "container", Registry: "registry.example", Image: "demo", Credential: &discovery.Credential{Token: "secret"}, AllowRedirects: true}, testTransport(func(r *http.Request) (*http.Response, error) {
		res := response(200, "{}")
		switch r.URL.Path {
		case "/v2/":
			res.StatusCode = 401
			res.Header.Set("WWW-Authenticate", `Bearer realm="https://auth.example/token",service="r"`)
		case "/token":
			if r.URL.Host != "auth.example" || r.Header.Get("Authorization") != "" || r.URL.Query().Get("scope") != "repository:demo:pull" {
				t.Fatal("foreign realm received credentials or wrong scope")
			}
			exchanges++
			return response(200, `{"token":"`+strings.Repeat("a", exchanges)+`"}`), nil
		case "/v2/demo/tags/list":
			res.StatusCode = 307
			res.Header.Set("Location", "/redirected/list")
		case "/redirected/list":
			if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("a", exchanges) {
				t.Fatal("lost same-origin auth")
			}
			if exchanges == 1 {
				return response(401, `{}`), nil
			}
			return response(200, `{"tags":["stable"]}`), nil
		case "/v2/demo/manifests/stable":
			if r.Method != "HEAD" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("a", exchanges) {
				t.Fatal("unexpected manifest request")
			}
			heads++
			switch heads {
			case 1:
				res.StatusCode = 401
			case 2:
				res.Header.Set("Docker-Content-Digest", a)
				res.Header.Set("Last-Modified", "Mon, 01 Jan 2024 00:00:00 GMT")
			case 3:
				res.Header.Set("Docker-Content-Digest", b)
			default:
				t.Fatal("extra manifest request")
			}
		default:
			t.Fatal("unexpected route", r.URL.Path)
		}
		return res, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scan.Tags(t.Context()); err != nil {
		t.Fatal(err)
	}
	old, err := scan.Resolve(t.Context(), tag)
	if err != nil || old.Digest != a || old.Modified == nil {
		t.Fatal(old, err)
	}
	fresh, err := scan.Resolve(t.Context(), tag)
	if err != nil {
		t.Fatal(err)
	}
	rows := []RegistryObservation{fresh}
	if err := scan.Enrich(t.Context(), rows, map[string]RegistryObservation{tag: old}); err != nil || rows[0].Digest != b || rows[0].Modified != nil || rows[0].Pushed != nil || rows[0].Registered != nil || exchanges != 3 {
		t.Fatal(rows, exchanges, err)
	}
}

func TestRegistryRefreshStopsAfterOneRetry(t *testing.T) {
	exchanges, reads := 0, 0
	scan, err := OpenRegistry(discovery.Source{Kind: "container", Registry: "ghcr.io", Image: "team/web"}, testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" {
			exchanges++
			return response(200, `{"token":"access"}`), nil
		}
		reads++
		if reads > 2 {
			t.Fatal("unbounded refresh")
		}
		return response(401, `{}`), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = scan.Tags(t.Context()); err == nil || err.Error() != "registry_authentication_failed" || exchanges != 2 || reads != 2 {
		t.Fatal(err, exchanges, reads)
	}
}

func TestPackagePagesAndCredentialBoundary(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, token := range []string{"opaque", "user:ghp_test"} {
		calls := 0
		scan, _ := OpenRegistry(discovery.Source{Kind: "container", Registry: "ghcr.io", Image: "team/nested/demo", Credential: &discovery.Credential{Token: token}}, testTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Header.Get("Authorization") != "Bearer ghp_test" || r.URL.Host != "api.github.com" {
				t.Fatal("untrusted API credential")
			}
			end, ok := r.Context().Deadline()
			if !ok || time.Until(end) > 2*time.Second {
				t.Fatal("missing optional request deadline")
			}
			if calls == 1 {
				return response(200, `{"login":"TEAM","type":"User"}`), nil
			}
			if r.URL.EscapedPath() != "/users/team/packages/container/nested%2Fdemo/versions" {
				t.Fatal(r.URL.EscapedPath())
			}
			if r.URL.Query().Get("page") == "1" {
				wrong := `{"name":"` + digest + `","metadata":{"container":{"tags":["other"]}},"created_at":"2023-01-01T00:00:00Z"}`
				return response(200, "["+strings.TrimSuffix(strings.Repeat(wrong+",", 100), ",")+"]"), nil
			}
			return response(200, `[{"name":"`+digest+`","metadata":{"container":{"tags":["stable"]}},"created_at":"2024-01-01T00:00:00Z"}]`), nil
		}))
		rows := []RegistryObservation{{Tag: "stable", Digest: digest}}
		if err := scan.Enrich(t.Context(), rows, nil); err != nil {
			t.Fatal(err)
		}
		if token == "opaque" && (calls != 0 || rows[0].Registered != nil) || token != "opaque" && (calls != 3 || rows[0].Registered == nil || rows[0].Registered.Year() != 2024 || rows[0].Pushed != nil) {
			t.Fatal(calls, rows)
		}
	}
}
