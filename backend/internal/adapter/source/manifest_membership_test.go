package source

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"net/http"
	"strings"
	"testing"
)

func TestManifestMembership(t *testing.T) {
	platform := "sha256:" + strings.Repeat("1", 64)
	other := "sha256:" + strings.Repeat("2", 64)
	member := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"manifests":[{"mediaType":%q,"digest":%q,"platform":{"os":"linux","architecture":"amd64"}}]}`, ociIndex, ociManifest, platform)
	hash := func(s string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(s))) }
	index := func(child string) string {
		return fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"manifests":[{"mediaType":%q,"digest":%q}]}`, dockerIndex, ociIndex, hash(child))
	}
	nested := index(member)
	deep := index(nested)
	tooDeep := index(deep)
	attest := strings.Replace(member, `"platform":`, `"annotations":{"vnd.docker.reference.type":"attestation-manifest"},"platform":`, 1)
	for _, v := range []struct {
		name, root, actual, want string
		code                     int
	}{
		{"match", member, platform, "confirmed", 200},
		{"foreign", member, other, "mismatch", 200},
		{"unavailable", member, platform, "unknown", 503},
		{"nested", nested, platform, "confirmed", 200},
		{"limit", tooDeep, platform, "unknown", 200},
		{"attestation", attest, platform, "mismatch", 200},
		{"tampered", member, platform, "unknown", 200},
		{"mirror-match", member, platform, "confirmed", 200},
		{"mirror-old", member, other, "mismatch", 200},
		{"different-repo", member, platform, "unbound", 200},
	} {
		t.Run(v.name, func(t *testing.T) {
			repo := "registry.test:5000/team/web:stable"
			if strings.HasPrefix(v.name, "mirror-") {
				repo = "mirror.test:5443/team/web:stable"
			}
			if v.name == "different-repo" {
				repo = "registry.test:5000/team/other:stable"
			}
			requests, probes := 0, 0
			read := ManifestMembership(func(_ context.Context, id int64) (discovery.Source, error) {
				if id != 9 {
					t.Fatal("wrong source")
				}
				return discovery.Source{Kind: "container", Registry: "registry.test:5000", Image: "team/web", CredentialName: "private", Credential: &discovery.Credential{Username: "user", Password: "fixture"}}, nil
			}, testTransport(func(r *http.Request) (*http.Response, error) {
				requests++
				if r.URL.Path == "/v2/" && r.URL.Host == "registry.test:5000" && r.Header.Get("Authorization") == "" {
					probes++
					res := response(401, `{}`)
					res.Header.Set("WWW-Authenticate", `Basic realm="registry"`)
					return res, nil
				}
				if r.Method != "GET" || r.URL.Host != "registry.test:5000" || r.Header.Get("Authorization") != registryHeader("user:fixture") {
					t.Fatal("unexpected registry request")
				}
				for _, b := range []string{v.root, nested, deep, member} {
					if r.URL.Path == "/v2/team/web/manifests/"+hash(b) {
						if v.name == "tampered" {
							b += " "
						}
						return response(v.code, b), nil
					}
				}
				t.Fatal("unexpected manifest")
				return nil, nil
			}))
			if got := read(t.Context(), 9, repo, hash(v.root), v.actual); got != v.want {
				t.Fatal(got, v.want)
			}
			if v.want == "unbound" && requests != 0 || v.want != "unbound" && probes != 1 {
				t.Fatal("unexpected registry requests or probes", requests, probes)
			}
		})
	}
}

func TestManifestMembershipAuthorization(t *testing.T) {
	manifest := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q}`, ociManifest)
	pinned := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest)))
	actual := "sha256:" + strings.Repeat("a", 64)
	token := &discovery.Credential{Token: "fixture"}
	basic := &discovery.Credential{Username: "user", Password: "fixture"}
	for _, tc := range []struct {
		name, host, realm string
		credential        *discovery.Credential
		status            int
	}{
		{"github", "ghcr.io", "ghcr.io/token", token, 200},
		{"github-basic", "ghcr.io", "ghcr.io/token", basic, 200},
		{"anonymous", "ghcr.io", "ghcr.io/token", nil, 200},
		{"hub", hubRegistry, "auth.docker.io/token", basic, 200},
		{"quay", "quay.io", "quay.io/v2/auth", basic, 200},
		{"harbor", "registry.example", "registry.example/service/token", basic, 200},
		{"external", "registry.example", "auth.example/token", token, 200},
		{"denied", "ghcr.io", "ghcr.io/token", token, 403},
		{"empty", "ghcr.io", "ghcr.io/token", token, 200},
		{"outage", "registry.example", "registry.example/service/token", basic, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := discovery.Source{Kind: "container", Registry: tc.host, Image: "team/web", Credential: tc.credential}
			if tc.credential != nil {
				s.CredentialName = "private"
			}
			exchanges, reads := 0, 0
			verify := ManifestMembership(func(context.Context, int64) (discovery.Source, error) {
				return s, nil
			}, testTransport(func(r *http.Request) (*http.Response, error) {
				auth := r.Header.Get("Authorization")
				if r.Method != "GET" {
					t.Fatal("unexpected method")
				}
				switch r.URL.Host + r.URL.Path {
				case tc.host + "/v2/":
					if auth != "" || tc.host == hubRegistry || tc.host == "ghcr.io" {
						t.Fatal("unexpected authenticated or redundant probe")
					}
					res := response(401, `{}`)
					res.Header.Set("WWW-Authenticate", `Bearer realm="https://`+tc.realm+`",service="test"`)
					return res, nil
				case tc.realm:
					exchanges++
					want := ""
					if r.URL.Host == tc.host {
						want = registryHeader(registryToken(tc.credential))
					}
					if auth != want || r.URL.Query().Get("scope") != "repository:team/web:pull" {
						t.Fatal("incorrect source or scope")
					}
					if tc.name == "empty" {
						return response(200, `{}`), nil
					}
					return response(tc.status, `{"access_token":"exchanged"}`), nil
				case tc.host + "/v2/team/web/manifests/" + pinned:
					reads++
					if auth != "Bearer exchanged" || r.Header.Get("Accept") != manifestAccept {
						t.Fatal("manifest requested without scoped authorization or media types")
					}
					return response(200, manifest), nil
				default:
					t.Fatal("unexpected endpoint")
					return nil, nil
				}
			}))
			got := verify(t.Context(), 31, "mirror.example/team/web:stable", pinned, actual)
			want, wantReads := "mismatch", 1
			if tc.status != 200 || tc.name == "empty" {
				want, wantReads = "unknown", 0
			}
			if got != want || exchanges != 1 || reads != wantReads {
				t.Fatal(got, exchanges, reads)
			}
		})
	}
}
