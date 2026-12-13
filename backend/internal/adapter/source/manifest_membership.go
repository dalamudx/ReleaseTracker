package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"io"
	"net/http"
	"strings"
)

// ManifestMembership only reads immutable manifests from the configured source. Neither Pod data nor a mutable tag chooses the HTTP origin or a credential.
func ManifestMembership(lookup func(context.Context, int64) (discovery.Source, error), transport http.RoundTripper) func(context.Context, int64, string, string, string) string {
	return func(ctx context.Context, id int64, image, pinned, actual string) string {
		if lookup == nil || id <= 0 || !sha256Digest.MatchString(pinned) || !sha256Digest.MatchString(actual) {
			return "unknown"
		}
		s, e := lookup(ctx, id)
		if e != nil {
			return "unknown"
		}
		r, e := OpenRegistry(s, transport)
		if e != nil {
			return "unknown"
		}
		repo, _, _ := strings.Cut(image, "@")
		if colon := strings.LastIndex(repo, ":"); colon > strings.LastIndex(repo, "/") {
			repo = repo[:colon]
		}
		// A pull-through mirror can change the host, never the bound repository or credentials.
		host, path, qualified := strings.Cut(repo, "/")
		if qualified && (host == r.origin.Host || host == "localhost" || strings.ContainsAny(host, ".:")) {
			repo = path
		}
		if r.origin.Host == hubRegistry {
			if !strings.Contains(repo, "/") {
				repo = "library/" + repo
			}
			if !strings.Contains(r.image, "/") {
				r.image = "library/" + r.image
			}
		}
		if repo != r.image {
			return "unbound"
		}
		return r.membership(ctx, strings.ToLower(pinned), strings.ToLower(actual))
	}
}

const ociIndex = "application/vnd.oci.image.index.v1+json"
const dockerIndex = "application/vnd.docker.distribution.manifest.list.v2+json"
const ociManifest = "application/vnd.oci.image.manifest.v1+json"
const dockerManifest = "application/vnd.docker.distribution.manifest.v2+json"

func (r *RegistryScan) membership(ctx context.Context, pinned, actual string) string {
	type node struct {
		digest string
		depth  int
	}
	todo := []node{{pinned, 0}}
	seen := map[string]bool{}
	incomplete := false
	for len(todo) > 0 {
		n := todo[0]
		todo = todo[1:]
		if seen[n.digest] {
			continue
		}
		if len(seen) >= 8 {
			return "unknown"
		}
		seen[n.digest] = true
		res, e := r.manifest(ctx, "GET", r.origin.String()+"/v2/"+r.image+"/manifests/"+n.digest)
		if e != nil {
			return "unknown"
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			return "unknown"
		}
		const max = 2_000_000
		b, e := io.ReadAll(io.LimitReader(res.Body, max+1))
		res.Body.Close()
		sum := sha256.Sum256(b)
		if e != nil || len(b) > max || "sha256:"+hex.EncodeToString(sum[:]) != n.digest {
			return "unknown"
		}
		var doc struct {
			SchemaVersion int
			MediaType     string
			Manifests     []struct {
				Digest, MediaType string
				Annotations       map[string]string
				Platform          struct{ OS, Architecture string }
			}
		}
		if json.Unmarshal(b, &doc) != nil || doc.SchemaVersion != 2 {
			return "unknown"
		}
		switch doc.MediaType {
		case ociManifest, dockerManifest:
			continue
		case ociIndex, dockerIndex:
		default:
			return "unknown"
		}
		if doc.Manifests == nil || len(doc.Manifests) > 100 {
			return "unknown"
		}
		for _, d := range doc.Manifests {
			if d.Annotations["vnd.docker.reference.type"] == "attestation-manifest" {
				continue
			}
			if !sha256Digest.MatchString(d.Digest) {
				incomplete = true
				continue
			}
			dg := strings.ToLower(d.Digest)
			switch d.MediaType {
			case ociManifest, dockerManifest:
				if d.Platform.OS == "" || d.Platform.OS == "unknown" || d.Platform.Architecture == "" || d.Platform.Architecture == "unknown" {
					incomplete = true
				} else if dg == actual {
					return "confirmed"
				}
			case ociIndex, dockerIndex:
				if n.depth < 2 {
					todo = append(todo, node{dg, n.depth + 1})
				} else {
					incomplete = true
				}
			default:
				incomplete = true
			}
		}
	}
	if incomplete {
		return "unknown"
	}
	return "mismatch"
}
