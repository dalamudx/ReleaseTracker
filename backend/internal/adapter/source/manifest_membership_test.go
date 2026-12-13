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
			requests := 0
			read := ManifestMembership(func(_ context.Context, id int64) (discovery.Source, error) {
				if id != 9 {
					t.Fatal("wrong source")
				}
				return discovery.Source{Kind: "container", Registry: "registry.test:5000", Image: "team/web", CredentialName: "private", Credential: &discovery.Credential{Username: "user", Password: "fixture"}}, nil
			}, testTransport(func(r *http.Request) (*http.Response, error) {
				requests++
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
			if v.name == "different-repo" && requests != 0 {
				t.Fatal("unbound registry read")
			}
		})
	}
}
