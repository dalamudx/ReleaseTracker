package runtimeprobe

import (
	"context"
	"maps"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
)

// Select every bound replica in dependency order, without touching the engine.
func composeUpdateMembers(kind string, project map[string]any, bindings deployplan.BoundServices) ([]dockerComposeMember, error) {
	if kind != "docker" && kind != "podman" || project["deployment_environment_type"] != kind || project["mode"] != "docker_compose" || text(project["project"]) == "" || len(bindings) == 0 {
		return nil, ErrResponse
	}
	var pod string
	rows, _ := project["snapshots"].([]any)
	seen := map[string]bool{}
	members := []dockerComposeMember{}
	for _, raw := range rows {
		row := obj(raw)
		service := text(row["compose_service"])
		b, selected := bindings[service]
		if !selected {
			continue
		}
		labels := obj(obj(row["create_config"])["labels"])
		owner := text(labels["com.docker.compose.project"])
		if kind == "podman" {
			if owner == "" {
				owner = text(labels["io.podman.compose.project"])
			}
			id := text(row["pod_id"])
			if !nativeContainerID.MatchString(id) || obj(row["pod_relation_payload"])["pod_id"] != id || pod != "" && pod != id {
				return nil, ErrWorkloadChanged
			}
			pod = id
		}
		if service == "" || row["compose_project"] != project["project"] || owner != project["project"] || labels["com.docker.compose.service"] != service || !nativeContainerID.MatchString(text(row["container_id"])) {
			return nil, ErrWorkloadChanged
		}
		image := text(row["image"])
		target, err := deployplan.ServiceImage(image, b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, b.Reference)
		if err != nil {
			return nil, err
		}
		pin, err := deployplan.ServiceImage(image, b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, "digest")
		if err != nil {
			return nil, err
		}
		snap := maps.Clone(row)
		delete(snap, "compose_service")
		delete(snap, "compose_project")
		members = append(members, dockerComposeMember{service, snap, target, pin})
		seen[service] = true
	}
	if len(seen) != len(bindings) {
		return nil, ErrWorkloadChanged
	}
	return members, nil
}

// SubmitDockerCompose derives the write set from database bindings and checkpoints the group before pulling images.
func SubmitDockerCompose(ctx context.Context, m deployenv.Material, ref map[string]any, key []byte, bindings deployplan.BoundServices, owner map[string]string, point deployplan.StackCheckpoint, record func(context.Context, string, string) error) error {
	if m.Kind != "docker" || point == nil {
		return ErrResponse
	}
	return submitNativeCompose(ctx, m, ref, key, bindings, owner, func(ctx context.Context, ev deployplan.Evidence, s, base map[string]any) (map[string]any, error) {
		return nil, point(ctx, ev, s, base)
	}, record)
}

func SubmitPodmanCompose(ctx context.Context, m deployenv.Material, ref map[string]any, key []byte, bindings deployplan.BoundServices, owner map[string]string, point deployplan.ContainerCheckpoint, record func(context.Context, string, string) error) error {
	if m.Kind != "podman" {
		return ErrResponse
	}
	return submitNativeCompose(ctx, m, ref, key, bindings, owner, point, record)
}

func submitNativeCompose(ctx context.Context, m deployenv.Material, ref map[string]any, key []byte, bindings deployplan.BoundServices, owner map[string]string, point deployplan.ContainerCheckpoint, record func(context.Context, string, string) error) error {
	if ref["mode"] != "docker_compose" || point == nil || record == nil {
		return ErrResponse
	}
	e, err := NewEngine(m)
	if err != nil {
		return err
	}
	defer e.Close()
	sample, err := e.composeAdmission(ctx, m, ref, key, bindings)
	if err != nil {
		return err
	}
	groups := map[string]any{}
	for _, raw := range sample.snapshot["snapshots"].([]any) {
		member := obj(raw)
		name := text(member["compose_service"])
		rows, _ := groups[name].([]any)
		groups[name] = append(rows, map[string]any{"id": member["container_id"], "image": member["image"], "image_id": obj(member["recovery_evidence"])["image_id"]})
	}
	base := map[string]any{"kind": "docker_compose", "containers": groups}
	var binding map[string]any
	permit := func(ctx context.Context) error {
		var err error
		binding, err = point(ctx, sample.evidence, sample.snapshot, base)
		return err
	}
	writes, err := deployplan.DockerComposeWrites(bindings, sample.evidence)
	if err != nil {
		return err
	}
	if len(writes) == 0 {
		return ErrWorkloadChanged
	}
	if m.Kind == "podman" {
		members, err := composeUpdateMembers("podman", sample.snapshot, writes)
		if err != nil {
			return err
		}
		if err := permit(ctx); err != nil {
			return err
		}
		byID := map[string]map[string]any{}
		rows, _ := binding["members"].([]any)
		for _, v := range rows {
			row := obj(v)
			byID[text(row["container_id"])] = row
		}
		images := map[string]string{}
		for _, m := range members {
			id := text(m.snapshot["container_id"])
			if byID[id] == nil {
				return ErrWorkloadChanged
			}
			if images[m.pin] == "" {
				images[m.pin], err = e.pullPodmanUpdateImage(ctx, m.pin, permit)
				if err != nil {
					return err
				}
			}
			if _, err := e.podmanUpdateCreate(ctx, m.snapshot, m.pin, images[m.pin]); err != nil {
				return err
			}
		}
		live, err := e.composeReview(ctx, ref)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(live, sample.snapshot) {
			return ErrWorkloadChanged
		}
		for _, m := range members {
			old := text(m.snapshot["container_id"])
			if _, err := e.replacePodmanUpdate(ctx, m.snapshot, byID[old], m.target, m.pin, images[m.pin], owner, permit, func(ctx context.Context, id string) error { return record(ctx, old, id) }); err != nil {
				return err
			}
		}
		return nil
	}
	return e.replaceDockerCompose(ctx, sample.snapshot, writes, owner, permit, record)
}

// Work only from the reviewed member IDs. A missing receipt stops the batch without retrying a write.
func (e *Engine) replaceDockerCompose(ctx context.Context, project map[string]any, bindings deployplan.BoundServices, owner map[string]string, permit func(context.Context) error, record func(context.Context, string, string) error) error {
	if permit == nil || record == nil {
		return ErrResponse
	}
	ref := map[string]any{"mode": "docker_compose", "project": project["project"]}
	live, err := e.composeReview(ctx, ref)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(live, project) {
		return ErrWorkloadChanged
	}
	members, err := composeUpdateMembers("docker", live, bindings)
	if err != nil {
		return err
	}
	pulled := map[string]bool{}
	for _, member := range members {
		if !pulled[member.pin] {
			if err := e.pullDockerUpdateImage(ctx, member.snapshot, member.pin, permit); err != nil {
				return err
			}
			pulled[member.pin] = true
		}
		if _, err := e.dockerUpdateCreate(ctx, member.snapshot, member.pin); err != nil {
			return err
		}
	}
	for _, member := range members {
		old := text(member.snapshot["container_id"])
		ref := map[string]any{"mode": "container", "container_id": old, "container_name": member.snapshot["container_name"]}
		if err := e.replaceDockerUpdate(ctx, ref, member.snapshot, member.target, member.pin, owner, permit, func(ctx context.Context, cid string) error { return record(ctx, old, cid) }); err != nil {
			return err
		}
	}
	return nil
}

type dockerComposeMember struct {
	service     string
	snapshot    map[string]any
	target, pin string
}
