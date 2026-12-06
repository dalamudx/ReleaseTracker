package runtimeprobe

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// replicaIntent does not confer write permission. Missing native identity leaves the ordinary review intact.
func (s StackReview) replicaIntent(c stackConfiguration, service, declared, digest string, key []byte) (recoveryObject, error) {
	peers := recoveryObject{}
	var previous, image string
	for id, raw := range c.inspections {
		v, err := stackJSON(raw)
		if err != nil {
			return nil, err
		}
		labels := obj(obj(v["Config"])["Labels"])
		name := text(labels["com.docker.compose.service"])
		if name == service {
			if previous != "" || labels["com.docker.compose.container-number"] != "1" {
				return nil, nil
			}
			previous, image = id, text(v["Image"])
			continue
		}
		start := text(obj(v["State"])["StartedAt"])
		if start == "" || name == "" {
			return nil, nil
		}
		peers[id] = recoveryObject{"service": name, "image": v["Image"], "started_at": start, "config": v["Config"], "host": v["HostConfig"], "mounts": v["Mounts"], "networks": obj(v["NetworkSettings"])["Networks"]}
	}
	if previous == "" || len(peers) == 0 {
		return nil, nil
	}
	unchanged, err := deployplan.ProtectedState(key, peers)
	if err != nil {
		return nil, err
	}
	stack, err := deployplan.ProtectedState(key, recoveryObject{"file": s.original, "env": s.env, "endpoint": s.ref.Endpoint, "stack": s.ref.ID, "name": s.ref.Name})
	if err != nil {
		return nil, err
	}
	return recoveryObject{"service": service, "replica": "1", "engine_id": c.evidence.Engine, "declared_image": declared, "approved_image": imageRepository(declared) + "@" + digest, "previous_container_id": previous, "previous_image_id": image, "peer_hash": unchanged, "stack_hash": stack}, nil
}

// ReadStackReplicaReplacement is read-only. The create acknowledgement must supply the exact new ID;
// never enroll an arbitrary container discovered after an ambiguous write.
func ReadStackReplicaReplacement(ctx context.Context, m runtimeconn.Material, ref, intent recoveryObject, key []byte, candidate string, owner map[string]string) (recoveryObject, error) {
	previous := text(intent["previous_container_id"])
	if !nativeContainerID.MatchString(candidate) || !nativeContainerID.MatchString(previous) || previous == candidate || !pinnedDigest.MatchString(text(intent["previous_image_id"])) {
		return nil, ErrWorkloadChanged
	}
	p, err := NewPortainer(m)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	s, err := p.ReviewStackImages(ctx, StackRef{portainerID(ref["endpoint_id"]), portainerID(ref["stack_id"]), text(ref["stack_name"])}, nil)
	if err != nil {
		return nil, err
	}
	spec, err := stackServiceSpec(s.original)
	service := text(intent["service"])
	decl := spec[service]
	pin := text(intent["approved_image"])
	repo, digest, ok := strings.Cut(pin, "@")
	if err != nil || !ok || !pinnedDigest.MatchString(digest) || len(spec) < 2 || decl.Replicas != 1 || decl.Image != intent["declared_image"] || repo != imageRepository(decl.Image) {
		return nil, ErrWorkloadChanged
	}
	decl.Image = pin
	spec[service] = decl
	raw := map[string][]byte{}
	inv, err := s.captureNativeSpec(ctx, nil, raw, spec)
	if err != nil {
		return nil, err
	}
	observed, err := s.replicaIntent(stackConfiguration{evidence: inv, inspections: raw}, service, text(intent["declared_image"]), digest, key)
	if err != nil || observed == nil || observed["previous_container_id"] != candidate {
		return nil, ErrWorkloadChanged
	}
	image := text(observed["previous_image_id"])
	observed["previous_container_id"], observed["previous_image_id"] = previous, intent["previous_image_id"]
	if !reflect.DeepEqual(observed, intent) {
		return nil, ErrWorkloadChanged
	}
	v, err := stackJSON(raw[candidate])
	if err != nil {
		return nil, err
	}
	row, err := stackBaselineMember(v)
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"managed-by", "target-id", "schema", "deployment-id"} {
		k = "releasetracker.io/" + k
		if owner[k] == "" || obj(row["markers"])[k] != owner[k] {
			return nil, ErrWorkloadChanged
		}
	}
	path, err := p.imageInspectPath(pin)
	if err != nil {
		return nil, err
	}
	b, err := p.get(ctx, path)
	if err != nil {
		return nil, err
	}
	var img deployplan.SSHImageRecord
	if json.Unmarshal(b, &img) != nil || img.ID != image || !img.HasRepositoryDigest(pin, digest) {
		return nil, ErrWorkloadChanged
	}
	again, err := p.ReviewStackImages(ctx, s.ref, nil)
	if err != nil || again.original != s.original || !reflect.DeepEqual(again.env, s.env) {
		return nil, ErrWorkloadChanged
	}
	engine, err := p.StackEngineIdentity(ctx, s.ref.Endpoint)
	if err != nil || engine != inv.Engine {
		return nil, ErrWorkloadChanged
	}
	return row, nil
}
