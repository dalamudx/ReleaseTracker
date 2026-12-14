package runtimeprobe

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
	"maps"
	"slices"
	"strings"
)

// ReadKubeAdmission only captures live evidence; the caller owns task validation and any later write authorization.
func ReadKubeAdmission(verify func(context.Context, int64, string, string, string) string) deployplan.ServiceAdmissionRead {
	return func(ctx context.Context, m runtimeconn.Material, ref map[string]any, key []byte, b deployplan.BoundServices) (deployplan.Evidence, error) {
		k, e := NewKubernetes(m)
		if e != nil {
			return deployplan.Evidence{}, e
		}
		defer k.Close()
		return k.readAdmission(ctx, m, ref, key, b, verify)
	}
}

func (k *Kubernetes) readAdmission(ctx context.Context, m runtimeconn.Material, ref map[string]any, key []byte, b deployplan.BoundServices, verify func(context.Context, int64, string, string, string) string) (deployplan.Evidence, error) {
	var zero deployplan.Evidence
	snapshot, e := k.WorkloadAdmissionSnapshot(ctx, WorkloadRef{Namespace: text(ref["namespace"]), Name: text(ref["name"]), Kind: text(ref["kind"])})
	if e != nil {
		return zero, e
	}
	return WorkloadSnapshotEvidence(ctx, m, ref, snapshot, key, b, verify)
}

// WorkloadSnapshotEvidence derives admission and the recovery point from the same observation.
func WorkloadSnapshotEvidence(ctx context.Context, m runtimeconn.Material, ref, snapshot map[string]any, key []byte, b deployplan.BoundServices, verify func(context.Context, int64, string, string, string) string) (deployplan.Evidence, error) {
	var zero deployplan.Evidence
	current := map[string]string{}
	for name, value := range obj(snapshot["containers"]) {
		current[name] = text(value)
	}
	targets, e := b.Resolve(current)
	if e != nil {
		return zero, e
	}
	workload := obj(snapshot["workload"])
	marker := map[string]any{}
	for _, meta := range []map[string]any{obj(workload["metadata"]), obj(obj(obj(workload["api_spec"])["template"])["metadata"])} {
		for _, field := range []string{"annotations", "labels"} {
			for name, value := range obj(meta[field]) {
				if value, ok := value.(string); ok {
					marker[name] = value
				}
			}
		}
	}
	artifacts := obj(obj(obj(snapshot["artifact_evidence"])["images"])["containers"])
	byRank := map[int]deployplan.Object{}
	for _, name := range slices.Sorted(maps.Keys(b)) {
		identity := text(artifacts[name])
		if identity == "" {
			identity = current[name]
		}
		for _, subject := range b[name].Proofs {
			proof, e := deployplan.KubeArtifactProof(subject.Selected, subject.Channel, name, current[name], targets[name], identity, "")
			if e != nil {
				return zero, e
			}
			_, actual, pinned := strings.Cut(identity, "@")
			var membership string
			if pinned && proof["same_artifact"] == false && verify != nil {
				id, ok := subject.Selected["source_id"].(json.Number)
				if !ok {
					return zero, deployplan.ErrEvidence
				}
				source, e := id.Int64()
				if e != nil || source <= 0 {
					return zero, deployplan.ErrEvidence
				}
				selected := subject.Selected["target"].([]any)
				membership = verify(ctx, source, targets[name], text(selected[1]), actual)
				proof, e = deployplan.KubeArtifactProof(subject.Selected, subject.Channel, name, current[name], targets[name], identity, membership)
				if e != nil {
					return zero, e
				}
			}
			// A Pod's platform manifest can differ from its parent index without a tag change.
			if current[name] == targets[name] && !strings.Contains(targets[name], "@") && proof["same_artifact"] == false && membership != "mismatch" {
				if membership == "unbound" {
					return zero, deployplan.ErrKubeImageRepository
				}
				return zero, deployplan.ErrKubeManifest
			}
			if _, exists := byRank[subject.Rank]; exists {
				return zero, deployplan.ErrEvidence
			}
			byRank[subject.Rank] = proof
		}
	}
	proofs := []deployplan.Object{}
	for _, rank := range slices.Sorted(maps.Keys(byRank)) {
		proofs = append(proofs, byRank[rank])
	}
	return deployplan.KubeAdmissionEvidence(m, ref, snapshot, targets, []deployplan.Object{marker}, proofs, key)
}
