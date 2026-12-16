package runtimeprobe

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"reflect"
)

// ReadKubeRecovery reads private configuration for a live review, never from HTTP-supplied coordinates.
func ReadKubeRecovery(ctx context.Context, m deployenv.Material, ref, snapshot recovery.Object) (recovery.Comparison, error) {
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
		if m.Kind == "podman" && ref["mode"] == "docker_compose" {
			if recovery.ValidateEngineCompose(m.Kind, ref, snapshot) != "" {
				return recovery.Comparison{}, recovery.ErrReview
			}
			live, err := e.composeReview(ctx, ref)
			if err != nil {
				return recovery.Comparison{}, err
			}
			again, err := e.composeReview(ctx, ref)
			if err != nil {
				return recovery.Comparison{}, err
			}
			if !reflect.DeepEqual(live, again) {
				return recovery.Comparison{}, ErrWorkloadChanged
			}
			return recovery.CompareEngineCompose(m.Kind, live, snapshot)
		}
		if m.Kind == "podman" {
			if snapshot["deployment_environment_type"] != "podman" {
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
		if ref["mode"] == "docker_compose" {
			rows, _ := snapshot["snapshots"].([]any)
			if len(rows) == 0 || snapshot["mode"] != "docker_compose" || snapshot["deployment_environment_type"] != "docker" || snapshot["project"] != ref["project"] {
				return recovery.Comparison{}, recovery.ErrReview
			}
			identity := obj(rows[0])["engine_identity"]
			if identity == nil || snapshot["engine_identity"] != nil && !reflect.DeepEqual(snapshot["engine_identity"], identity) {
				return recovery.Comparison{}, recovery.ErrReview
			}
			for _, raw := range rows {
				if !reflect.DeepEqual(obj(raw)["engine_identity"], identity) {
					return recovery.Comparison{}, recovery.ErrReview
				}
			}
			live, err := e.composeReview(ctx, ref)
			if err != nil {
				return recovery.Comparison{}, err
			}
			if !reflect.DeepEqual(live["engine_identity"], identity) {
				return recovery.Comparison{}, ErrWorkloadChanged
			}
			again, err := e.composeReview(ctx, ref)
			if err != nil {
				return recovery.Comparison{}, err
			}
			if !reflect.DeepEqual(live, again) {
				return recovery.Comparison{}, ErrWorkloadChanged
			}
			return recovery.CompareDockerCompose(live, snapshot)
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
