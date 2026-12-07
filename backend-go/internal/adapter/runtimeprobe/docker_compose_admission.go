package runtimeprobe

import (
	"context"
	"maps"
	"reflect"
	"slices"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func (e *Engine) composeAdmission(ctx context.Context, m runtimeconn.Material, ref deployplan.Object, key []byte, bindings deployplan.BoundServices) (containerSample, error) {
	read := func() (containerSample, error) {
		var zero containerSample
		snap, err := e.composeReview(ctx, ref)
		if err != nil {
			return zero, err
		}
		current := map[string]string{}
		ids := map[string][]string{}
		markers := []deployplan.Object{}
		for _, raw := range snap["snapshots"].([]any) {
			row := obj(raw)
			name := text(row["compose_service"])
			current[name] = text(row["image"])
			ids[name] = append(ids[name], text(obj(row["recovery_evidence"])["image_id"]))
			markers = append(markers, obj(obj(row["create_config"])["labels"]))
		}
		targets, err := bindings.Resolve(current)
		if err != nil {
			return zero, err
		}
		byRank := map[int]deployplan.Object{}
		for name, binding := range bindings {
			for _, subject := range binding.Proofs {
				if _, exists := byRank[subject.Rank]; exists {
					return zero, deployplan.ErrEvidence
				}
				proof, err := e.ReadEngineArtifact(ctx, subject.Selected, subject.Channel, name, current[name], targets[name], ids[name])
				if err != nil {
					return zero, err
				}
				byRank[subject.Rank] = proof
			}
		}
		proofs := []deployplan.Object{}
		for _, rank := range slices.Sorted(maps.Keys(byRank)) {
			proofs = append(proofs, byRank[rank])
		}
		ev, err := deployplan.ComposeAdmissionEvidence(m, ref, snap, targets, markers, proofs, key)
		if err != nil {
			return zero, err
		}
		return containerSample{snapshot: snap, evidence: ev}, nil
	}
	first, err := read()
	if err != nil {
		return containerSample{}, err
	}
	second, err := read()
	if err != nil {
		return containerSample{}, err
	}
	if !reflect.DeepEqual(first.evidence, second.evidence) || m.Kind == "docker" && !reflect.DeepEqual(first.snapshot, second.snapshot) {
		return containerSample{}, ErrResponse
	}
	return second, nil
}
