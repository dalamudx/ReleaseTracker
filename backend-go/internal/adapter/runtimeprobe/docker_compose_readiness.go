package runtimeprobe

import (
	"context"
	"maps"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// ReadDockerComposeReplacements never enrolls new members from discovery: each selected ID must have a saved receipt.
func ReadDockerComposeReplacements(ctx context.Context, m runtimeconn.Material, key []byte, p map[string]any) (map[string]any, error) {
	rows, _ := p["members"].([]any)
	if (m.Kind != "docker" && m.Kind != "podman") || len(rows) == 0 || text(p["project"]) == "" {
		return nil, ErrWorkloadChanged
	}
	e, err := NewEngine(m)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	ref := map[string]any{"mode": "docker_compose", "project": p["project"]}
	group, err := e.composeReview(ctx, ref)
	if err != nil {
		return nil, err
	}
	if m.Kind == "docker" && (text(p["engine_id"]) == "" || obj(group["engine_identity"])["daemon_id"] != p["engine_id"]) {
		return nil, ErrWorkloadChanged
	}
	peers := map[string]any{}
	for _, raw := range group["snapshots"].([]any) {
		row := obj(raw)
		peers[text(row["container_id"])] = row
	}
	groups := map[string]any{}
	for _, raw := range rows {
		member := obj(raw)
		cid, service := text(member["candidate_id"]), text(member["service"])
		row := obj(peers[cid])
		if cid == "" || service == "" || row == nil || row["compose_service"] != service || row["container_name"] != member["name"] || obj(obj(row["create_config"])["labels"])["com.docker.compose.container-number"] != member["replica"] {
			return nil, ErrWorkloadChanged
		}
		delete(peers, cid)
		point := maps.Clone(member)
		point["engine_id"], point["owner"] = p["engine_id"], p["owner"]
		var observed map[string]any
		if m.Kind == "podman" {
			pod := text(member["pod_id"])
			if !nativeContainerID.MatchString(pod) || row["pod_id"] != pod {
				return nil, ErrWorkloadChanged
			}
			observed, err = e.readPodmanReplacement(ctx, point, pod)
		} else {
			observed, err = e.readDockerReplacement(ctx, point)
		}
		if err != nil {
			return nil, err
		}
		members, _ := groups[service].([]any)
		groups[service] = append(members, observed)
	}
	hash, err := deployplan.ProtectedState(key, peers)
	if err != nil || hash != p["peer_hash"] {
		return nil, ErrWorkloadChanged
	}
	after, err := e.composeReview(ctx, ref)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(group, after) {
		return nil, ErrWorkloadChanged
	}
	return map[string]any{"kind": "docker_compose", "containers": groups}, nil
}
