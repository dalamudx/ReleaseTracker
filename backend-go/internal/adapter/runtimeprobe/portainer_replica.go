package runtimeprobe

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// replicaIntent does not confer write permission. Missing native identity leaves the ordinary review intact.
func (s StackReview) replicaIntent(c stackConfiguration, service, declared, digest string, key []byte) (recoveryObject, error) {
	peers := recoveryObject{}
	n := c.evidence.Services[service].Replicas
	if n < 1 || n > len(c.inspections) {
		return nil, nil
	}
	members := make([]any, n)
	seen := 0
	for id, raw := range c.inspections {
		v, err := stackJSON(raw)
		if err != nil {
			return nil, err
		}
		labels := obj(obj(v["Config"])["Labels"])
		name := text(labels["com.docker.compose.service"])
		if name == service {
			slot := text(labels["com.docker.compose.container-number"])
			number, e := strconv.Atoi(slot)
			if e != nil || number < 1 || number > n || strconv.Itoa(number) != slot || members[number-1] != nil || v["Id"] != id || !nativeContainerID.MatchString(id) || !pinnedDigest.MatchString(text(v["Image"])) {
				return nil, nil
			}
			members[number-1] = recoveryObject{"replica": slot, "previous_container_id": id, "previous_image_id": v["Image"]}
			seen++
			continue
		}
		start := text(obj(v["State"])["StartedAt"])
		if start == "" || name == "" {
			return nil, nil
		}
		peers[id] = recoveryObject{"service": name, "image": v["Image"], "started_at": start, "config": v["Config"], "host": v["HostConfig"], "mounts": v["Mounts"], "networks": obj(v["NetworkSettings"])["Networks"]}
	}
	if seen != n || len(peers) == 0 {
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
	intent := recoveryObject{"service": service, "engine_id": c.evidence.Engine, "declared_image": declared, "approved_image": imageRepository(declared) + "@" + digest, "peer_hash": unchanged, "stack_hash": stack}
	if n == 1 {
		for k, v := range members[0].(recoveryObject) {
			intent[k] = v
		}
	} else {
		intent["members"] = members
	}
	return intent, nil
}

// ReadStackReplicaReplacement is read-only. The create acknowledgement must supply the exact new ID;
// never enroll an arbitrary container discovered after an ambiguous write.
func ReadStackReplicaReplacement(ctx context.Context, m runtimeconn.Material, ref, intent recoveryObject, key []byte, candidate string, owner map[string]string) (recoveryObject, error) {
	rows, err := ReadStackReplicaReplacements(ctx, m, ref, intent, key, []string{candidate}, owner)
	if err != nil {
		return nil, err
	}
	return rows[0], nil
}

// ReadStackReplicaReplacements matches each returned container ID to its reviewed Compose slot.
func ReadStackReplicaReplacements(ctx context.Context, m runtimeconn.Material, ref, intent recoveryObject, key []byte, candidates []string, owner map[string]string) ([]recoveryObject, error) {
	members, multi := intent["members"].([]any)
	if !multi {
		members = []any{intent}
	}
	if len(members) == 0 || len(candidates) != len(members) || multi && len(members) < 2 {
		return nil, ErrWorkloadChanged
	}
	ids := map[string]bool{}
	for n, v := range members {
		member := obj(v)
		old := text(member["previous_container_id"])
		cid := candidates[n]
		if member["replica"] != strconv.Itoa(n+1) || !nativeContainerID.MatchString(old) || !nativeContainerID.MatchString(cid) || ids[old] || ids[cid] || cid == old || !pinnedDigest.MatchString(text(member["previous_image_id"])) {
			return nil, ErrWorkloadChanged
		}
		ids[old], ids[cid] = true, true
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
	if err != nil || !ok || !pinnedDigest.MatchString(digest) || len(spec) < 2 || decl.Replicas != len(candidates) || decl.Image != intent["declared_image"] || repo != imageRepository(decl.Image) {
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
	if err != nil || observed == nil {
		return nil, ErrWorkloadChanged
	}
	rows := make([]recoveryObject, len(candidates))
	for n, cid := range candidates {
		member := obj(members[n])
		now := observed
		if multi {
			slots, ok := observed["members"].([]any)
			if !ok || len(slots) != len(members) {
				return nil, ErrWorkloadChanged
			}
			now = obj(slots[n])
		}
		if now["previous_container_id"] != cid || now["previous_image_id"] != inv.Services[service].ImageID {
			return nil, ErrWorkloadChanged
		}
		now["previous_container_id"], now["previous_image_id"] = member["previous_container_id"], member["previous_image_id"]
		v, e := stackJSON(raw[cid])
		if e != nil {
			return nil, e
		}
		row, e := stackBaselineMember(v)
		if e != nil {
			return nil, e
		}
		for _, k := range []string{"managed-by", "target-id", "schema", "deployment-id"} {
			k = "releasetracker.io/" + k
			if owner[k] == "" || obj(row["markers"])[k] != owner[k] {
				return nil, ErrWorkloadChanged
			}
		}
		rows[n] = row
	}
	if !reflect.DeepEqual(observed, intent) {
		return nil, ErrWorkloadChanged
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
	if json.Unmarshal(b, &img) != nil || img.ID != inv.Services[service].ImageID || !img.HasRepositoryDigest(pin, digest) {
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
	return rows, nil
}
