package sqlite

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
	"github.com/gin-gonic/gin"
)

const previewPath = "/api/trackers/source-preview"

func previewRouter(t *testing.T, q *Queue, wire discoveryTransport) *gin.Engine {
	t.Helper()
	// Make any write, including an update to an existing row, fail during preview.
	q.db.SetMaxOpenConns(1)
	execQueue(t, q, `PRAGMA query_only=ON`)
	r := gin.New()
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	controller.RegisterSourcePreview(r, access, uc.SourcePreview{
		Resolve:   q.PreviewDiscoverySource,
		NewReader: func() fetch.Reader { return source.ReleaseReader(wire) },
	})
	return r
}

func previewResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestSourcePreviewGitHub(t *testing.T) {
	q, _ := newTestQueue(t)
	admin := "Bearer " + fixtureApprover(t, q)
	execQueue(t, q, `UPDATE credentials SET type='github' WHERE name='synthetic'`)
	status, notes := 200, "Custom notes"
	r := previewRouter(t, q, func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.Host != "api.github.com" || req.Header.Get("Authorization") != "Bearer synthetic credential" {
			t.Fatal("unexpected GitHub request or credential")
		}
		switch req.URL.RequestURI() {
		case "/repos/demo/app/releases?per_page=4":
			if status == 404 {
				return previewResponse(status, `{"message":"Repository not found"}`), nil
			}
			if status != 200 {
				return previewResponse(status, `{"message":"synthetic credential"}`), nil
			}
			return previewResponse(200, `[]`), nil
		case "/repos/demo/app/tags?per_page=4":
			return previewResponse(200, `[{"name":"v1.9.0"},{"name":"v2.0.0"},{"name":"v1.10.0"}]`), nil
		case "/repos/demo/app/contents/notes/v1.9.0.md?ref=v1.9.0":
			return previewResponse(404, "synthetic credential"), nil
		case "/repos/demo/app/contents/notes/v1.10.0.md?ref=v1.10.0":
			return previewResponse(200, notes), nil
		default:
			t.Fatalf("unexpected path %s", req.URL.RequestURI())
			return nil, nil
		}
	})
	call := fixtureJSONCaller(t, r)
	cfg := fields{"repo": "demo/app", "fallback_tags": true}
	body := fields{
		"name": "unsaved", "primary_changelog_source_key": "git", "fetch_limit": 4,
		"sources": []fields{{"source_type": "github", "source_key": "git", "credential_name": "synthetic", "source_config": cfg,
			"release_channels": []fields{{"release_channel_key": "current", "name": "stable", "include_pattern": "^v1[.]"}}}},
		"release_notes": fields{"source": "custom_changelog", "changelog_source_key": "git", "path_template": "notes/{tag}.md", "ref_strategy": "release_tag", "extraction_mode": "whole_file"},
	}
	res := call("POST", previewPath, admin, body)
	var got uc.PreviewResult
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &got) != nil || len(got.Items) != 2 || got.Selected != "v1.10.0" || got.Warning == "" || got.Items[0].Body != "" || got.Items[1].Body != notes || got.Items[1].Version != "v1.10.0" || strings.Contains(res.Body.String(), "synthetic") {
		t.Fatalf("unexpected changelog preview (%d)", res.Code)
	}
	draft := body["sources"].([]fields)[0]
	channels := draft["release_channels"].([]fields)
	draft["release_channels"] = append(channels, fields{"release_channel_key": "legacy", "name": "beta", "include_pattern": "^v1[.]9[.]"})
	res = call("POST", previewPath, admin, body)
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &got) != nil || got.SelectedByChannel["stable"] != "v1.10.0" || got.SelectedByChannel["beta"] != "v1.9.0" {
		t.Fatal("expected separate channel winners from one preview")
	}
	draft["release_channels"] = channels
	notes = "Echo: synthetic credential"
	for _, status = range []int{200, 403} {
		res = call("POST", previewPath, admin, body)
		if res.Code != 502 || !strings.Contains(res.Body.String(), `"detail":"upstream_`) || strings.Contains(res.Body.String(), "synthetic") {
			t.Fatal("unsafe or unclassified upstream response")
		}
	}
	status = 404
	res = call("POST", previewPath, admin, body)
	if res.Code != 502 || res.Body.String() != `{"detail":"upstream_http_404","upstream":"Repository not found"}` {
		t.Fatal("missing public upstream diagnostic")
	}
	status = 200
	body["fallback_tags"], cfg["fallback_tags"] = true, false
	res = call("POST", previewPath, admin, body)
	if res.Code != 200 || res.Body.String() != `{"items":[]}` {
		t.Fatal("source-level false did not override tracker fallback")
	}
}

func TestSourcePreviewAuthorizationAndValidation(t *testing.T) {
	q, _ := newTestQueue(t)
	admin, viewer := fixtureApprover(t, q), fixtureNonAdminToken(t, q)
	r := previewRouter(t, q, func(*http.Request) (*http.Response, error) {
		t.Fatal("rejected preview attempted source I/O")
		return nil, nil
	})
	call := fixtureJSONCaller(t, r)
	draft := fields{"source_key": "git", "source_type": "github", "source_config": fields{"repo": "demo/app"}}
	body := fields{"name": "unsaved", "primary_changelog_source_key": "git", "sources": []fields{draft}}
	if call("POST", previewPath, "", body).Code != 401 || call("POST", previewPath, "Bearer "+viewer, body).Code != 403 {
		t.Fatal("expected administrator authentication")
	}
	req := httptest.NewRequest("POST", previewPath, nil)
	req.Header.Set("Cookie", "releasetracker-access="+admin)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatal("expected CSRF validation")
	}
	reject := func() {
		t.Helper()
		res := call("POST", previewPath, "Bearer "+admin, body)
		if res.Code != 422 || !strings.Contains(res.Body.String(), `"detail":`) {
			t.Fatalf("expected invalid config, got %d", res.Code)
		}
	}
	for _, name := range []string{"missing", "synthetic"} {
		draft["credential_name"] = name
		reject()
	}
	delete(draft, "credential_name")
	body["sources"] = []fields{draft, {"source_key": "other", "source_type": "github", "source_config": fields{"repo": "demo/other"}}}
	reject()
	body["sources"] = []fields{}
	reject()
	if call("POST", previewPath, "Bearer "+admin, strings.Repeat("x", 1<<20)).Code != 413 {
		t.Fatal("oversized request accepted")
	}
}

func TestSourcePreviewContainer(t *testing.T) {
	q, _ := newTestQueue(t)
	admin := "Bearer " + fixtureApprover(t, q)
	digest := "sha256:" + strings.Repeat("a", 64)
	r := previewRouter(t, q, func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "registry.example" || req.URL.Path != "/v2/" && req.Header.Get("Authorization") != "Bearer synthetic credential" {
			t.Fatal("unexpected registry request or credential")
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /v2/":
			return previewResponse(200, "{}"), nil
		case "GET /v2/demo/app/tags/list":
			return previewResponse(200, `{"tags":["latest","1.2.0","1.9.0"]}`), nil
		case "HEAD /v2/demo/app/manifests/1.9.0":
			res := previewResponse(200, "")
			res.Header.Set("Docker-Content-Digest", digest)
			return res, nil
		default:
			t.Fatalf("unexpected registry request %s", req.URL.Path)
			return nil, nil
		}
	})
	body := fields{"name": "draft", "primary_changelog_source_key": "oci", "fetch_limit": 1,
		"sources": []fields{{"source_key": "oci", "source_type": "container", "credential_name": "synthetic",
			"source_config": fields{"registry": "registry.example", "image": "demo/app"}}}}
	res := fixtureJSONCaller(t, r)("POST", previewPath, admin, body)
	var got uc.PreviewResult
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &got) != nil || len(got.Items) != 1 || got.Selected != "1.9.0" || got.Items[0].Digest != digest || got.Items[0].Tag != got.Selected {
		t.Fatalf("unexpected registry preview (%d)", res.Code)
	}
}

func TestSourcePreviewHelm(t *testing.T) {
	q, _ := newTestQueue(t)
	admin := "Bearer " + fixtureApprover(t, q)
	execQueue(t, q, `UPDATE credentials SET type='helm',token='fixture:private-value' WHERE name='synthetic'`)
	if _, err := q.SaveSetting(t.Context(), "system.oci_registry_redirects_enabled", "true"); err != nil {
		t.Fatal(err)
	}
	r := previewRouter(t, q, func(req *http.Request) (*http.Response, error) {
		user, pass, ok := req.BasicAuth()
		if req.Method != "GET" || req.URL.Host != "charts.example" || !ok || user != "fixture" || pass != "private-value" {
			t.Fatal("expected authenticated index lookup only")
		}
		if req.URL.Path == "/index.yaml" {
			res := previewResponse(302, "")
			res.Header.Set("Location", "/stable/index.yaml")
			return res, nil
		}
		if req.URL.Path != "/stable/index.yaml" {
			t.Fatal("unexpected chart preview path")
		}
		return previewResponse(200, `entries:
  app:
    - {version: "1.0.0", appVersion: "4.0.0"}
    - {version: "1.1.0", appVersion: "3.0.0", digest: "chart-digest"}`), nil
	})
	body := fields{"name": "draft", "primary_changelog_source_key": "chart",
		"sources": []fields{{"source_key": "chart", "source_type": "helm", "credential_name": "synthetic",
			"source_config": fields{"repo": "https://charts.example", "chart": "app"}}}}
	res := fixtureJSONCaller(t, r)("POST", previewPath, admin, body)
	var got uc.PreviewResult
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &got) != nil || len(got.Items) != 2 || got.Selected != "1.1.0" || got.Items[0].Version != "3.0.0" || got.Items[0].Digest != "chart-digest" {
		t.Fatalf("unexpected chart preview (%d)", res.Code)
	}
}
