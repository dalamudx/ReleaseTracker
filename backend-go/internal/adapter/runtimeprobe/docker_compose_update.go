package runtimeprobe

import (
	"context"
	"maps"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

// Preflight every selected replica before stopping any member of the project.
func (e *Engine) dockerComposeUpdateMembers(ctx context.Context, project map[string]any, bindings deployplan.BoundServices) ([]dockerComposeMember, error) {
	if project["runtime_type"] != "docker" || project["mode"] != "docker_compose" || len(bindings) == 0 {
		return nil, ErrResponse
	}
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
		if service == "" || row["compose_project"] != project["project"] || labels["com.docker.compose.project"] != project["project"] || labels["com.docker.compose.service"] != service || !nativeContainerID.MatchString(text(row["container_id"])) {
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
		if _, err = e.dockerUpdateCreate(ctx, snap, pin); err != nil {
			return nil, err
		}
		members = append(members, dockerComposeMember{service, snap, target, pin})
		seen[service] = true
	}
	if len(seen) != len(bindings) {
		return nil, ErrWorkloadChanged
	}
	return members, nil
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
	members, err := e.dockerComposeUpdateMembers(ctx, live, bindings)
	if err != nil {
		return err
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
