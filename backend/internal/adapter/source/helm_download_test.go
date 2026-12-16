package source

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

func TestDownloadHelmChartVerifiesDigest(t *testing.T) {
	archive := []byte("fake-tgz-chart-payload")
	sum := sha256.Sum256(archive)
	digest := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.yaml":
			w.Write([]byte("apiVersion: v1\nentries:\n  demo:\n    - version: 1.2.3\n      digest: " + digest + "\n      urls:\n        - charts/demo-1.2.3.tgz\n"))
		case "/charts/demo-1.2.3.tgz":
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := discovery.Source{Kind: "helm", Repo: srv.URL, Chart: "demo"}
	got, err := DownloadHelmChart(t.Context(), s, "1.2.3", "sha256:"+digest, srv.Client().Transport)
	if err != nil || string(got) != string(archive) {
		t.Fatalf("DownloadHelmChart valid: err=%v len=%d", err, len(got))
	}
	if _, err := DownloadHelmChart(t.Context(), s, "1.2.3", "sha256:"+strings.Repeat("0", 64), srv.Client().Transport); err == nil {
		t.Fatal("expected digest mismatch to be rejected")
	}
}

func TestHelmReleaseAssetRedirect(t *testing.T) {
	const archive = "verified archive"
	sum := sha256.Sum256([]byte(archive))
	digest := hex.EncodeToString(sum[:])
	const asset = "https://release-assets.githubusercontent.com/package?signature=private"
	for _, tc := range []struct {
		name, location, body string
		enabled, follow, ok  bool
	}{
		{"enabled", asset, archive, true, true, true},
		{"disabled", asset, archive, false, false, false},
		{"changed", asset, "changed", true, true, false},
		{"untrusted", "https://release-assets.githubusercontent.com.example.org/pkg", archive, true, false, false},
		{"downgrade", "http://release-assets.githubusercontent.com/pkg", archive, true, false, false},
		{"userinfo", "https://user@release-assets.githubusercontent.com/pkg", archive, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := discovery.Source{Kind: "helm", Repo: "https://charts.example", Chart: "demo", AllowRedirects: tc.enabled}
			followed := false
			_, err := DownloadHelmChart(t.Context(), s, "1.0", digest, testTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "charts.example":
					return response(200, "entries: {demo: [{version: '1.0', urls: ['https://github.com/org/repo/releases/download/v1/pkg.tgz']}]}"), nil
				case "github.com":
					res := response(302, `{"message":"private"}`)
					res.Header.Set("Location", tc.location)
					return res, nil
				default:
					followed = true
					if r.URL.String() != asset || len(r.Header) != 0 {
						t.Fatal("unexpected redirect destination or headers")
					}
					return response(200, tc.body), nil
				}
			}))
			if followed != tc.follow || (err == nil) != tc.ok {
				t.Fatal(followed, err)
			}
			if !followed && (err.Error() != "upstream_http_302" || classifiedFailure(err).Upstream != nil) {
				t.Fatal("unexpected redirect diagnostic", err)
			}
		})
	}
}

func TestHelmCredentials(t *testing.T) {
	for _, token := range []string{"fixture", "name:abc:xyz"} {
		s := discovery.Source{Kind: "helm", Repo: "https://chart.example", Chart: "demo", Limit: 1, Credential: &discovery.Credential{Token: token}}
		wire := testTransport(func(r *http.Request) (*http.Response, error) {
			if token == "fixture" {
				if r.Header.Get("Authorization") != "Bearer fixture" {
					t.Fatal("missing bearer token")
				}
			} else if user, pass, ok := r.BasicAuth(); !ok || user != "name" || pass != "abc:xyz" {
				t.Fatal("incorrect basic authentication")
			}
			switch r.URL.Path {
			case "/index.yaml":
				return response(200, "entries: {demo: [{version: '1.2.3', urls: ['chart.tgz']}]}"), nil
			case "/chart.tgz":
				return response(200, "archive"), nil
			default:
				t.Fatal(r.URL.Path)
				return nil, nil
			}
		})
		if rows, err := FetchReleases(t.Context(), s, wire, stable); err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		if data, err := DownloadHelmChart(t.Context(), s, "1.2.3", "", wire); err != nil || string(data) != "archive" {
			t.Fatal(err)
		}
	}
}

func TestHelmBasicDiagnostic(t *testing.T) {
	s := discovery.Source{Kind: "helm", Repo: "https://chart.example", Chart: "demo", Limit: 1, Credential: &discovery.Credential{Token: "name:abc:xyz"}}
	for _, echoed := range []string{"abc:xyz", "bmFtZTphYmM6eHl6"} {
		_, err := FetchReleases(t.Context(), s, testTransport(func(*http.Request) (*http.Response, error) {
			return response(401, `{"message":"Invalid `+echoed+`"}`), nil
		}), stable)
		failure, ok := err.(*HTTPFailure)
		if !ok || failure.diagnostic == nil || failure.diagnostic.Message != "" {
			t.Fatal("exposed basic credential")
		}
	}
}
