package runtimeprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"gopkg.in/yaml.v3"
	"maps"
	"net/url"
	"slices"
	"strings"
)

func (p *Portainer) imageInspectPath(image string) (string, error) {
	segments := strings.Split(image, "/")
	for i, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return "", ErrStack
		}
		segments[i] = strings.ReplaceAll(url.QueryEscape(segment), "+", "%20")
	}
	return fmt.Sprintf("%s/%d/docker/images/%s/json", p.target, p.endpointID, strings.Join(segments, "/")), nil
}

// VerifyLocalImages is a pre-write read. Never pull an image to make an old snapshot pass. Only the original reviewed file and its native recovery evidence may supply the aliases.
func (s StackReview) VerifyLocalImages(ctx context.Context, evidence StackEvidence) error {
	p := s.client
	if p == nil || evidence.Schema != 1 || evidence.Engine == "" || s.ref.Endpoint != p.endpointID {
		return ErrStack
	}
	declared, e := stackServiceSpec(s.original)
	if e != nil || len(declared) != len(evidence.Services) {
		return ErrStack
	}
	var doc struct {
		Services map[string]struct {
			PullPolicy string `yaml:"pull_policy"`
		}
	}
	if yaml.Unmarshal([]byte(s.original), &doc) != nil {
		return ErrStack
	}
	paths := map[string]string{}
	for service, v := range declared {
		saved, ok := evidence.Services[service]
		if !ok || saved.Image != v.Image || saved.Replicas != v.Replicas || !pinnedDigest.MatchString(saved.ImageID) {
			return ErrStack
		}
		segments := strings.Split(v.Image, "/")
		last := segments[len(segments)-1]
		if !strings.Contains(v.Image, "@") && (!strings.Contains(last, ":") || strings.HasSuffix(last, ":latest")) && doc.Services[service].PullPolicy != "never" {
			return ErrStack
		}
		path, e := p.imageInspectPath(v.Image)
		if e != nil {
			return e
		}
		if id, exists := paths[path]; exists && id != saved.ImageID {
			return ErrStack
		}
		paths[path] = saved.ImageID
	}
	engine, e := p.StackEngineIdentity(ctx, s.ref.Endpoint)
	if e != nil {
		return e
	}
	if engine != evidence.Engine {
		return ErrStack
	}
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		b, e := p.get(ctx, path)
		if e != nil {
			return e
		}
		var img struct {
			ID string `json:"Id"`
		}
		if json.Unmarshal(b, &img) != nil || img.ID != paths[path] {
			return ErrStack
		}
	}
	return nil
}
