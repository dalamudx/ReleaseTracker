package deployplan

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"maps"
)

// ContainerAdmissionEvidence projects a captured single container; no recovery data is returned in the public diff.
func ContainerAdmissionEvidence(m runtimeconn.Material, ref, snapshot Object, target string, currentDigest *string, markers, proofs []Object, key []byte) (Evidence, error) {
	var zero Evidence
	mode := ref["mode"]
	if mode != nil && mode != "container" || m.Kind != "docker" && m.Kind != "podman" || snapshot["runtime_type"] != m.Kind || snapshot["mode"] != nil && snapshot["mode"] != "container" || snapshot["snapshots"] != nil || snapshot["pod_id"] != nil && snapshot["pod_id"] != "" {
		return zero, ErrEvidence
	}
	image, _ := snapshot["image"].(string)
	id, _ := snapshot["container_id"].(string)
	name, _ := ref["container_name"].(string)
	liveName, _ := snapshot["container_name"].(string)
	config, ok := snapshot["create_config"].(Object)
	if image == "" || target == "" || id == "" || !ok || config == nil || name != "" && name != liveName || name == "" && ref["container_id"] != id {
		return zero, ErrEvidence
	}
	physical := maps.Clone(ref)
	if name != "" {
		delete(physical, "container_id")
	}
	observed, err := recovery.ProjectEngineContainer(snapshot)
	if err != nil {
		return zero, err
	}
	observed["create_config"].(Object)["image"] = image
	desired := recovery.NormalizeConfiguration(observed)
	desired["create_config"].(Object)["image"] = target
	var credential any
	if m.CredentialID != nil {
		credential = *m.CredentialID
	}
	runtime, err := digest(Object{"type": m.Kind, "config": m.Config, "credential_id": credential})
	if err != nil {
		return zero, err
	}
	targetID, err := digest(Object{"mode": "container", "target": physical})
	if err != nil {
		return zero, err
	}
	artifacts := Object{"recovery": snapshot["recovery_evidence"], "preserved_host_config": snapshot["host_config"], "pod_relation": snapshot["pod_relation_payload"], "images": nil, "members": []any{}}
	state, err := ProtectedState(key, Object{"configuration": observed, "identity": recovery.LiveIdentity(snapshot, nil), "artifacts": artifacts})
	if err != nil {
		return zero, err
	}
	diff := recovery.ContainerConfigurationDiff(observed, desired)
	observed["native_configuration"] = Object{}
	desired["native_configuration"] = Object{}
	currentHash, err := ConfigurationHash(key, observed)
	if err != nil {
		return zero, err
	}
	desiredHash, err := ConfigurationHash(key, desired)
	if err != nil {
		return zero, err
	}
	var current any
	if currentDigest != nil {
		current = *currentDigest
	}
	return Evidence{Runtime: m.Kind + ":" + runtime, Target: targetID, Configuration: Object{"mode": "container", "target": physical, "current_image": image, "current_digest": current, "runtime_configuration": state}, Markers: markers, Recovery: "container_config", VersionEvidence: proofs, ConfigurationHash: &currentHash, DesiredHash: &desiredHash, ConfigurationDiff: Object{"scope": "container_configuration", "lines": diff.Lines, "truncated": diff.Truncated}}, nil
}
