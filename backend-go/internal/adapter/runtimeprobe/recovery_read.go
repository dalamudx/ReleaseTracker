package runtimeprobe

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// ReadKubeRecovery reads private configuration for a live review, never from HTTP-supplied coordinates.
func ReadKubeRecovery(ctx context.Context, m runtimeconn.Material, ref, snapshot recovery.Object) (recovery.Comparison, error) {
	if m.Kind == "portainer" {
		op, err := PrepareStackRecovery(ctx, m, ref, snapshot)
		if err != nil {
			return recovery.Comparison{}, err
		}
		defer op.Close()
		return op.Comparison(), nil
	}
	if m.Kind == "docker" || m.Kind == "podman" {
		e, err := NewEngine(m)
		if err != nil {
			return recovery.Comparison{}, err
		}
		defer e.Close()
		if m.Kind == "podman" {
			if snapshot["runtime_type"] != "podman" {
				return recovery.Comparison{}, recovery.ErrReview
			}
			inspect, err := e.inspectContainer(ctx, ref)
			if err != nil {
				return recovery.Comparison{}, err
			}
			if _, err = checkedContainer(inspect, ref, snapshot); err != nil {
				return recovery.Comparison{}, err
			}
			image, err := e.containerImage(ctx, inspect)
			if err != nil {
				return recovery.Comparison{}, err
			}
			live, err := engineReviewSnapshot("podman", inspect, image, nil)
			if err != nil {
				return recovery.Comparison{}, err
			}
			return recovery.CompareEngineContainer(live, snapshot)
		}
		return e.reviewDockerContainer(ctx, ref, snapshot)
	}
	k, e := NewKubernetes(m)
	if e != nil {
		return recovery.Comparison{}, e
	}
	defer k.Close()
	r, e := k.ReviewWorkloadRecovery(ctx, WorkloadRef{Namespace: text(ref["namespace"]), Name: text(ref["name"]), Kind: text(ref["kind"])}, snapshot)
	if e != nil {
		return recovery.Comparison{}, e
	}
	return r.Comparison(), nil
}
