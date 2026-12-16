package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/fernet/fernet-go"
)

type discoveryTransport func(*http.Request) (*http.Response, error)

func (f discoveryTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestDiscoverySourceUsesOnlyItsBoundCredential(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	seal := func(v string) string {
		b, err := fernet.EncryptAndSign([]byte(v), q.key)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	execQueue(t, q, `UPDATE credentials SET type='github' WHERE name='synthetic'`)
	execQueue(t, q, `INSERT INTO trackers(name,type,credential_name,created_at,updated_at,fetch_limit,fetch_timeout,fallback_tags,github_fetch_mode) VALUES('tracker','github','synthetic','now','now',4,9,1,'graphql_first')`)
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'tracker','now','now')`)
	execQueue(t, q, `INSERT INTO credentials(name,type,token,secrets,created_at,updated_at) VALUES('pull','docker',?,json_object('username',?,'password',?),'now','now')`, seal("unused-pull-token"), seal("pull-user"), seal("pull-secret"))
	execQueue(t, q, `INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,credential_name,source_config,created_at,updated_at) VALUES(10,71,'gh','github','synthetic','{"repo":"example/demo","fetch_mode":"rest_first"}','now','now'),(11,71,'oci','container','pull','{"registry":"registry.example","image":"example/demo"}','now','now')`)
	execQueue(t, q, `UPDATE aggregate_trackers SET release_notes_config='{"source":"custom_changelog","changelog_source_key":"gh","path_template":"notes/{tag}.md"}' WHERE id=71`)
	gh, err := q.DiscoverySource(ctx, 10)
	if err != nil || gh.Key != "gh" || gh.Notes.SourceKey != "gh" || gh.Notes.Path != "notes/{tag}.md" || gh.Limit != 4 || gh.Timeout != 9*time.Second || !gh.FallbackTags || gh.Mode != "rest_first" {
		t.Fatal("GitHub source policy mismatch", err)
	}
	okResponse := func(body string) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
	}
	count := 0
	_, err = source.FetchGitHub(ctx, gh, discoveryTransport(func(r *http.Request) (*http.Response, error) {
		count++
		if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer synthetic credential" || r.URL.Query().Get("per_page") != "4" {
			t.Fatal("wrong GitHub route")
		}
		return okResponse("[]"), nil
	}), func(source.GitHubRelease) bool { return true })
	if err != nil || count != 2 {
		t.Fatal(count, err)
	}
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.fallback_tags',json('false')) WHERE id=10`)
	if override, err := q.DiscoverySource(ctx, 10); err != nil || override.FallbackTags {
		t.Fatal("source should override inherited tag fallback", err)
	}
	oci, err := q.DiscoverySource(ctx, 11)
	if err != nil || oci.AllowRedirects {
		t.Fatal(err)
	}
	wire, err := json.Marshal(oci)
	if err != nil || strings.Contains(string(wire), "pull-secret") || strings.Contains(string(wire), "unused-pull-token") {
		t.Fatal("unexpected credential serialization")
	}
	scan, err := source.OpenRegistry(oci, discoveryTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "registry.example" {
			t.Fatal("wrong registry")
		}
		if r.URL.Path == "/v2/" {
			if r.Header.Get("Authorization") != "" {
				t.Fatal("probe unexpectedly authenticated")
			}
			return okResponse("{}"), nil
		}
		user, password, ok := r.BasicAuth()
		if !ok || user != "pull-user" || password != "pull-secret" {
			t.Fatal("wrong registry credential")
		}
		return okResponse(`{"tags":["stable"]}`), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	tags, err := scan.Tags(ctx)
	if err != nil || len(tags) != 1 || tags[0] != "stable" {
		t.Fatal(tags, err)
	}
	execQueue(t, q, `INSERT INTO settings(key,value,updated_at) VALUES('system.oci_registry_redirects_enabled','true','now') ON CONFLICT(key) DO UPDATE SET value='true'`)
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET credential_name='missing' WHERE id IN (10,11)`)
	oci, err = q.DiscoverySource(ctx, 11)
	if err != nil || !oci.AllowRedirects || oci.Credential != nil {
		t.Fatal("unexpected missing credential fallback")
	}
	if _, err = source.OpenRegistry(oci, nil); err == nil {
		t.Fatal("accepted missing named registry credential")
	}
	gh, err = q.DiscoverySource(ctx, 10)
	if err != nil || !gh.AllowRedirects || gh.Credential != nil {
		t.Fatal("borrowed tracker-level credential")
	}
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET credential_name='pull' WHERE id=11`)
	execQueue(t, q, `UPDATE credentials SET secrets=json_object('password','gAAAAA-invalid') WHERE name='pull'`)
	if _, err = q.DiscoverySource(ctx, 11); !errors.Is(err, errPair) {
		t.Fatal("broken ciphertext did not fail closed")
	}
	execQueue(t, q, `UPDATE aggregate_trackers SET enabled=0 WHERE id=71`)
	if _, err = q.DiscoverySource(ctx, 11); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("disabled tracker returned source input")
	}
}

func TestConfiguredProviderRoutes(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'configured','now','now')`)
	for _, c := range []struct{ kind, config, host, path, header, auth string }{
		{"gitlab", `{"project":"group/sub/demo"}`, "gitlab.com", "/api/v4/projects/group%2Fsub%2Fdemo/releases", "PRIVATE-TOKEN", "synthetic credential"},
		{"gitea", `{"repo":"group/demo","instance":"https://forge.example/git/"}`, "forge.example", "/git/api/v1/repos/group/demo/releases", "Authorization", "token synthetic credential"},
		{"helm", `{"repo":"https://helm.example/charts/","chart":"demo"}`, "helm.example", "/charts/index.yaml", "Authorization", "Bearer synthetic credential"},
	} {
		t.Run(c.kind, func(t *testing.T) {
			execQueue(t, q, `UPDATE credentials SET type=? WHERE name='synthetic'`, c.kind)
			execQueue(t, q, `INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,credential_name,source_config,created_at,updated_at) VALUES(17,71,?,?,'synthetic',?,'now','now')`, c.kind, c.kind, c.config)
			s, err := q.DiscoverySource(t.Context(), 17)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			rows, err := source.FetchReleases(t.Context(), s, discoveryTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != c.host || r.URL.EscapedPath() != c.path || r.Header.Get(c.header) != c.auth {
					t.Fatal("wrong configured endpoint or credential")
				}
				return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("sensitive body"))}, nil
			}), func(discovery.Release) bool { return true })
			if calls != 1 || rows != nil || err == nil || err.Error() != "upstream_http_403" {
				t.Fatal("denied scan returned evidence or private error", calls)
			}
			execQueue(t, q, `DELETE FROM aggregate_tracker_sources WHERE id=17`)
		})
	}
}
