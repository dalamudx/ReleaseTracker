package deployplan

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
	"maps"
	"slices"
	"strings"
)

// SSHImageRecord contains only identity fields from image inspect, never configuration or environment.
type SSHImageRecord struct {
	ID                    string `json:"Id"`
	RepoTags, RepoDigests []string
}

func canonicalImageID(v string) string {
	if !imageDigest.MatchString(v) {
		return ""
	}
	return "sha256:" + strings.TrimPrefix(v, "sha256:")
}
func splitArtifact(ref string) (string, string, string) {
	if ref == "" || strings.Contains(ref, "://") {
		return "", "", ""
	}
	name, d, _ := strings.Cut(ref, "@")
	tag := ""
	if i := strings.LastIndexByte(name, ':'); i > strings.LastIndexByte(name, '/') {
		name, tag = name[:i], name[i+1:]
	}
	parts := strings.Split(name, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return "", "", ""
		}
	}
	if len(parts) == 1 || !strings.ContainsAny(parts[0], ".:") && parts[0] != "localhost" {
		parts = append([]string{"docker.io"}, parts...)
	}
	if parts[0] == "registry-1.docker.io" || parts[0] == "index.docker.io" {
		parts[0] = "docker.io"
	}
	if len(parts) == 2 && parts[0] == "docker.io" {
		parts = []string{"docker.io", "library", parts[1]}
	}
	return strings.Join(parts, "/"), tag, canonicalImageID(d)
}

// SSHArtifactProof intersects aliases on the actual running image IDs. Pulling a tag can move it and must not change the pre-write review.
func SSHArtifactProof(selected, channel Object, service, current, target string, running []string, records map[string]SSHImageRecord) (Object, error) {
	return localArtifactProof(selected, channel, service, current, target, running, records, true)
}

// StackArtifactProof keeps selected tags among the native aliases, and a matching repository digest additionally requires the local target alias to resolve to the running image.
func StackArtifactProof(selected, channel Object, service, current, target string, running SSHImageRecord, targetID string) (Object, error) {
	return EngineArtifactProof(selected, channel, service, current, target, []string{running.ID}, map[string]SSHImageRecord{canonicalImageID(running.ID): running}, targetID)
}

// EngineArtifactProof checks the local target alias against every running member, without pulling it.
func EngineArtifactProof(selected, channel Object, service, current, target string, running []string, records map[string]SSHImageRecord, targetID string) (Object, error) {
	p, err := localArtifactProof(selected, channel, service, current, target, running, records, false)
	if err != nil {
		return nil, err
	}
	if service == "" {
		p["service"] = nil
	}
	if p["same_artifact"] == true {
		ids := p["image_ids"].([]any)
		p["same_artifact"] = len(ids) == 1 && ids[0] == canonicalImageID(targetID)
	}
	return p, nil
}

// HasRepositoryDigest matches the manifest within its repository, not the local image configuration ID.
func (r SSHImageRecord) HasRepositoryDigest(reference, digest string) bool {
	repo, _, _ := splitArtifact(reference)
	digest = canonicalImageID(digest)
	if repo == "" || digest == "" {
		return false
	}
	for _, alias := range r.RepoDigests {
		name, _, d := splitArtifact(alias)
		if name == repo && d == digest {
			return true
		}
	}
	return false
}
func localArtifactProof(selected, channel Object, service, current, target string, running []string, records map[string]SSHImageRecord, excludeSelected bool) (Object, error) {
	desired, _ := selected["target"].([]any)
	if len(desired) != 2 {
		return nil, ErrEvidence
	}
	tag, _ := desired[0].(string)
	digest, _ := desired[1].(string)
	digest = canonicalImageID(digest)
	repo, _, _ := splitArtifact(current)
	to, pull, _ := splitArtifact(target)
	inc, _ := channel["include_pattern"].(string)
	exc, _ := channel["exclude_pattern"].(string)
	typ, _ := channel["type"].(string)
	rules, e := channelrule.Compile(inc, exc)
	if e != nil {
		return nil, e
	}
	pin := version.PinnedAlias(inc)
	same := len(running) > 0 && digest != "" && repo != "" && repo == to
	ids := map[string]bool{}
	var common map[string]bool
	for _, id := range running {
		id = canonicalImageID(id)
		r, ok := records[id]
		if id == "" || !ok || canonicalImageID(r.ID) != id {
			same = false
			common = map[string]bool{}
			continue
		}
		ids[id] = true
		tags := map[string]bool{}
		for _, ref := range r.RepoTags {
			rr, t, _ := splitArtifact(ref)
			if rr != repo || t == "" || excludeSelected && (t == tag || t == pull) || !selection.Eligible("container", typ, pin, t, false) {
				continue
			}
			ok, e := rules.Accepts(t)
			if e != nil {
				return nil, e
			}
			if ok {
				tags[t] = true
			}
		}
		if common == nil {
			common = tags
		} else {
			maps.DeleteFunc(common, func(t string, _ bool) bool { return !tags[t] })
		}
		same = same && r.HasRepositoryDigest(target, digest)
	}
	list := func(v map[string]bool) []any {
		a := []any{}
		for _, s := range slices.Sorted(maps.Keys(v)) {
			a = append(a, s)
		}
		return a
	}
	return Object{"source_id": selected["source_id"], "channel_name": selected["channel"], "service": service, "target": desired, "channel": channel, "aliases": list(common), "image_ids": list(ids), "same_artifact": same}, nil
}
