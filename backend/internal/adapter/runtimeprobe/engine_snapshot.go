package runtimeprobe

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
)

// CaptureEngineSnapshot reads immutable IDs twice; a display tag never proves a local image exists.
func CaptureEngineSnapshot(ctx context.Context, m runtimeconn.Material, ref recovery.Object) (recovery.Object, error) {
	if m.Kind != "docker" && m.Kind != "podman" {
		return nil, ErrResponse
	}
	e, err := NewEngine(m)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	if ref["mode"] == "container" {
		v, err := e.reviewContainer(ctx, ref, func(_, snap recovery.Object) (deployplan.Evidence, error) {
			return deployplan.Evidence{}, e.checkCapturedImage(ctx, snap)
		})
		return v.snapshot, err
	}
	snap, err := e.composeReview(ctx, ref)
	if err != nil {
		return nil, err
	}
	for _, raw := range snap["snapshots"].([]any) {
		if err := e.checkCapturedImage(ctx, obj(raw)); err != nil {
			return nil, err
		}
	}
	again, err := e.composeReview(ctx, ref)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(snap, again) {
		return nil, ErrWorkloadChanged
	}
	completeComposeSnapshot(snap, ref)
	return snap, nil
}

func (e *Engine) checkCapturedImage(ctx context.Context, row recovery.Object) error {
	id, err := recovery.CapturedEngineImage(row)
	if err != nil {
		return err
	}
	_, err = e.localRecoveryImage(ctx, id)
	return err
}

func completeComposeSnapshot(snap, ref recovery.Object) {
	images := map[string]string{}
	for _, raw := range snap["snapshots"].([]any) {
		row := obj(raw)
		images[text(row["compose_service"])] = text(row["image"])
	}
	parts := []string{}
	for _, s := range slices.Sorted(maps.Keys(images)) {
		parts = append(parts, s+"="+images[s])
	}
	snap["image"] = strings.Join(parts, "; ")
	services, _ := ref["services"].([]any)
	snap["services"] = append([]any{}, services...)
}
