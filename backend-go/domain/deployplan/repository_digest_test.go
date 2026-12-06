package deployplan

import (
	"strings"
	"testing"
)

func TestRepositoryScopedManifest(t *testing.T) {
	d := "sha256:" + strings.Repeat("a", 64)
	image := SSHImageRecord{ID: "sha256:" + strings.Repeat("b", 64), RepoDigests: []string{"docker.io/library/alpine@" + d}}
	if !image.HasRepositoryDigest("alpine:3.21", d) || image.HasRepositoryDigest("private.example/alpine:3.21", d) || image.HasRepositoryDigest("alpine:3.21", image.ID) || image.HasRepositoryDigest("alpine:3.21", "") {
		t.Fatal("manifest did not match by repository and digest")
	}
}
