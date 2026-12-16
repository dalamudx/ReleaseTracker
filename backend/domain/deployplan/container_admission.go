package deployplan

import (
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"maps"
)

// ContainerAdmissionEvidence projects a captured single container; no recovery data is returned in the public diff.
func ContainerAdmissionEvidence(m deployenv.Material, ref, snapshot Object, target string, currentDigest *string, markers, proofs []Object, key []byte) (Evidence, error) {
	var zero Evidence
	mode := ref["mode"]
	if mode != nil && mode != "container" || m.Kind != "docker" && m.Kind != "podman" || snapshot["deployment_environment_type"] != m.Kind || snapshot["mode"] != nil && snapshot["mode"] != "container" || snapshot["snapshots"] != nil || snapshot["pod_id"] != nil && snapshot["pod_id"] != "" {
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
	var current any
	if currentDigest != nil {
		current = *currentDigest
	}
	return engineAdmissionEvidence(m, Object{"mode": "container", "target": physical, "current_image": image, "current_digest": current}, snapshot, observed, desired, "container_config", markers, proofs, key)
}

func engineAdmissionEvidence(m deployenv.Material, configuration, snapshot, observed, desired Object, scope string, markers, proofs []Object, key []byte) (Evidence, error) {
	var zero Evidence
	var credential any
	if m.CredentialID != nil {
		credential = *m.CredentialID
	}
	runtime, err := digest(Object{"type": m.Kind, "config": m.Config, "credential_id": credential})
	if err != nil {
		return zero, err
	}
	targetID, err := digest(Object{"mode": configuration["mode"], "target": configuration["target"]})
	if err != nil {
		return zero, err
	}
	identity, artifacts := engineStateParts(snapshot)
	state, err := ProtectedState(key, Object{"configuration": observed, "identity": legacyjson.EnvironmentV1(identity, "members"), "artifacts": artifacts})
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
	configuration["runtime_configuration"] = state
	public := Object{"scope": diff.Scope, "lines": diff.Lines, "truncated": diff.Truncated}
	if diff.PinsObserved {
		public["pins_observed_addresses"] = true
	}
	return Evidence{Runtime: m.Kind + ":" + runtime, Target: targetID, Configuration: configuration, Markers: markers, Recovery: scope, VersionEvidence: proofs, ConfigurationHash: &currentHash, DesiredHash: &desiredHash, ConfigurationDiff: public}, nil
}

// Member order is part of the released identity and artifact HMAC, unlike the name-keyed configuration.
func engineStateParts(snapshot Object) (Object, Object) {
	identity := recovery.LiveIdentity(snapshot, nil)
	members, _ := snapshot["snapshots"].([]any)
	ids := make([]any, 0, len(members))
	evidence := make([]any, 0, len(members))
	for _, raw := range members {
		row := raw.(Object)
		i, a := engineStateParts(row)
		ids = append(ids, i)
		evidence = append(evidence, a)
	}
	identity["members"] = ids
	return identity, Object{"recovery": snapshot["recovery_evidence"], "preserved_host_config": snapshot["host_config"], "pod_relation": snapshot["pod_relation_payload"], "images": nil, "members": evidence}
}
