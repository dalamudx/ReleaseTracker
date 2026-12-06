package runtimeprobe

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// ReadStackNativeState never pulls an image. A matching tag alone is not evidence of what a container runs.
func ReadStackNativeState(ctx context.Context, m runtimeconn.Material, ref, submission map[string]any) (map[string]any, map[string]any, error) {
	p, err := NewPortainer(m)
	if err != nil {
		return nil, nil, err
	}
	defer p.Close()
	s, err := p.ReviewStackImages(ctx, StackRef{portainerID(ref["endpoint_id"]), portainerID(ref["stack_id"]), text(ref["stack_name"])}, nil)
	if err != nil {
		return nil, nil, err
	}
	raw := map[string][]byte{}
	inventory, err := s.captureNative(ctx, nil, raw)
	if err != nil {
		return nil, nil, err
	}
	targets, digests := obj(submission["targets"]), obj(submission["digests"])
	if submission["engine_id"] != inventory.Engine || len(targets) != len(inventory.Services) {
		return nil, nil, ErrWorkloadChanged
	}
	groups, immutable := recoveryObject{}, recoveryObject{}
	for _, id := range slices.Sorted(maps.Keys(raw)) {
		inspect, e := stackJSON(raw[id])
		if e != nil {
			return nil, nil, e
		}
		row, e := stackBaselineMember(inspect)
		if e != nil {
			return nil, nil, e
		}
		name := text(obj(obj(inspect["Config"])["Labels"])["com.docker.compose.service"])
		rows, _ := groups[name].([]any)
		groups[name] = append(rows, row)
	}
	aliases := map[string]deployplan.SSHImageRecord{}
	for name, service := range inventory.Services {
		if service.Image != targets[name] {
			return nil, nil, ErrWorkloadChanged
		}
		img, ok := aliases[service.Image]
		if !ok {
			path, e := p.imageInspectPath(service.Image)
			if e != nil {
				return nil, nil, e
			}
			b, e := p.get(ctx, path)
			if e != nil {
				return nil, nil, e
			}
			if json.Unmarshal(b, &img) != nil || !pinnedDigest.MatchString(img.ID) {
				return nil, nil, ErrStack
			}
			aliases[service.Image] = img
		}
		if img.ID == service.ImageID && img.HasRepositoryDigest(service.Image, text(digests[name])) {
			immutable[name] = service.ImageID
		}
	}
	engine, err := p.StackEngineIdentity(ctx, s.ref.Endpoint)
	if err != nil || engine != inventory.Engine {
		return nil, nil, ErrStack
	}
	return recoveryObject{"kind": "portainer_stack", "containers": groups}, immutable, nil
}
