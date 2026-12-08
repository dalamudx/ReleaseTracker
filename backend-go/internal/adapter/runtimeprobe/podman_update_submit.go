package runtimeprobe

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// SubmitPodmanContainer uses the queue's current lineage member, never a name-only authorization.
func SubmitPodmanContainer(ctx context.Context, m runtimeconn.Material, ref map[string]any, key []byte, bindings deployplan.BoundServices, owner map[string]string, point deployplan.ContainerCheckpoint, record func(context.Context, string) error) error {
	b, ok := bindings[""]
	if !ok || len(bindings) != 1 || m.Kind != "podman" || ref["mode"] != "container" || point == nil || record == nil {
		return ErrResponse
	}
	e, err := NewEngine(m)
	if err != nil {
		return err
	}
	defer e.Close()
	sample, err := e.containerAdmission(ctx, m, ref, key, bindings)
	if err != nil {
		return err
	}
	s := sample.snapshot
	image := text(s["image"])
	target, err := deployplan.ServiceImage(image, b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, b.Reference)
	if err != nil {
		return err
	}
	pin, err := deployplan.ServiceImage(image, b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, "digest")
	if err != nil {
		return err
	}
	old := map[string]any{"id": s["container_id"], "image": image, "image_id": obj(s["recovery_evidence"])["image_id"]}
	base := map[string]any{"kind": "container", "containers": map[string]any{"container": []any{old}}}
	var member map[string]any
	permit := func(ctx context.Context) error {
		var err error
		member, err = point(ctx, sample.evidence, s, base)
		if err != nil {
			return err
		}
		if member == nil || member["container_id"] != s["container_id"] {
			return ErrWorkloadChanged
		}
		return nil
	}
	iid, err := e.pullPodmanUpdateImage(ctx, pin, permit)
	if err != nil {
		return err
	}
	_, err = e.replacePodmanUpdate(ctx, s, member, target, pin, iid, owner, permit, record)
	return err
}
