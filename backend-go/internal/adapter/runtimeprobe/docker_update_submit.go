package runtimeprobe

import (
	"context"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// SubmitDockerContainer takes its manifest from the persisted binding, not an API argument.
func SubmitDockerContainer(ctx context.Context, m runtimeconn.Material, ref map[string]any, key []byte, bindings deployplan.BoundServices, owner map[string]string, point deployplan.StackCheckpoint, record func(context.Context, string) error) error {
	b, ok := bindings[""]
	if !ok || len(bindings) != 1 || m.Kind != "docker" || ref["mode"] != "container" || point == nil || record == nil {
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
	baseline := map[string]any{"kind": "container", "containers": map[string]any{"container": []any{old}}}
	permit := func(ctx context.Context) error { return point(ctx, sample.evidence, s, baseline) }
	if err := e.pullDockerUpdateImage(ctx, s, pin, permit); err != nil {
		return err
	}
	return e.replaceDockerUpdate(ctx, ref, s, target, pin, owner, permit, record)
}
