package runtimeprobe

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// ReadKubeRecovery reads private configuration for a live review, never from HTTP-supplied coordinates.
func ReadKubeRecovery(ctx context.Context, m runtimeconn.Material, ref, snapshot recovery.Object) (recovery.Comparison, error) {
	if m.Kind == "docker" {
		e, err := NewEngine(m)
		if err != nil {
			return recovery.Comparison{}, err
		}
		defer e.Close()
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
