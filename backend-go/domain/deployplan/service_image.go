package deployplan

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"regexp"
	"strings"
)

var containerReference = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.:_/@-]*$`)

type ServiceCoordinate struct {
	SourceImage, Registry, Tag, Digest, Selection, Reference string
	Proofs                                                   []SSHProofSubject
}
type SSHProofSubject struct {
	Rank              int
	Selected, Channel Object
}
type BoundServices map[string]ServiceCoordinate
type SSHSourceRead func(context.Context, runtimeconn.Material, *runtimeconn.Material, map[string]any, runtimeconn.SSHProjectOwner, []byte, BoundServices) (runtimeconn.SSHSourceReview, error)

func (b BoundServices) Resolve(current map[string]string) (map[string]string, error) {
	if len(b) == 0 {
		return nil, ErrEvidence
	}
	targets := map[string]string{}
	for service, c := range b {
		v, e := ServiceImage(current[service], c.SourceImage, c.Registry, c.Tag, c.Digest, c.Selection, c.Reference)
		if e != nil {
			return nil, e
		}
		targets[service] = v
	}
	return targets, nil
}

// ServiceImage renders a previously confirmed container coordinate. A tag reference and a digest reference select different runtime behavior; do not silently change the configured mode.
func ServiceImage(current, image, registry, tag, digest, selection, reference string) (string, error) {
	if current == "" || tag == "" {
		return "", ErrEvidence
	}
	base := current
	switch selection {
	case "replace_tag_on_current_image":
	case "use_tracker_image_and_tag":
		base = strings.Trim(strings.TrimSpace(image), "/")
		if base == "" {
			return "", ErrEvidence
		}
		r := strings.TrimRight(strings.TrimSpace(registry), "/")
		r = strings.TrimPrefix(strings.TrimPrefix(r, "https://"), "http://")
		first, _, _ := strings.Cut(base, "/")
		if r != "" && first != "localhost" && !strings.ContainsAny(first, ".:") {
			if r == "registry-1.docker.io" {
				r = "docker.io"
			}
			base = r + "/" + base
		}
	default:
		return "", ErrEvidence
	}
	base, _, _ = strings.Cut(base, "@")
	if i := strings.LastIndex(base, ":"); i > strings.LastIndex(base, "/") {
		base = base[:i]
	}
	var ref string
	switch reference {
	case "tag":
		ref = base + ":" + tag
	case "digest":
		if !strings.HasPrefix(digest, "sha256:") || !imageDigest.MatchString(digest) {
			return "", ErrEvidence
		}
		ref = base + "@" + digest
	default:
		return "", ErrEvidence
	}
	if base == "" || len(ref) > 2048 || !containerReference.MatchString(ref) {
		return "", ErrEvidence
	}
	return ref, nil
}
