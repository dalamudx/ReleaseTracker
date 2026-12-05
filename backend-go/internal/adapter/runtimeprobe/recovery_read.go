package runtimeprobe

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// ReadKubeRecovery opens a scoped client for this GET. All coordinates and credentials come from the reviewed executor, not the HTTP body.
func ReadKubeRecovery(ctx context.Context, m runtimeconn.Material, ref, snapshot recovery.Object) (recovery.Comparison, error) {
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
