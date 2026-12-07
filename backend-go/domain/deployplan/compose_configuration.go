package deployplan

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// ComposeAdmissionEvidence projects private group configuration, proposing image changes only for selected services.
func ComposeAdmissionEvidence(m runtimeconn.Material, ref, snapshot Object, targets map[string]string, markers, proofs []Object, key []byte) (Evidence, error) {
	kind := m.Kind
	project, _ := ref["project"].(string)
	if ref["mode"] != "docker_compose" || len(targets) == 0 {
		return Evidence{}, ErrEvidence
	}
	members, ok := snapshot["snapshots"].([]any)
	if !ok || len(members) == 0 || project == "" || (kind != "docker" && kind != "podman") || snapshot["mode"] != "docker_compose" || snapshot["runtime_type"] != kind || snapshot["project"] != project {
		return Evidence{}, ErrEvidence
	}
	containers := Object{}
	services := map[string]string{}
	images := Object{}
	ids := map[string]bool{}
	for _, item := range members {
		row, _ := item.(Object)
		name, _ := row["container_name"].(string)
		id, _ := row["container_id"].(string)
		service, _ := row["compose_service"].(string)
		image, _ := row["image"].(string)
		cfg, _ := row["create_config"].(Object)
		if row["runtime_type"] != kind || row["compose_project"] != project || name == "" || containers[name] != nil || id == "" || ids[id] || service == "" || image == "" || cfg == nil || row["snapshots"] != nil || (row["pod_id"] != nil && row["pod_id"] != "") {
			return Evidence{}, ErrEvidence
		}
		if prev, ok := images[service]; ok && prev != image {
			return Evidence{}, ErrEvidence
		}
		images[service] = image
		projected, err := recovery.ProjectEngineContainer(row)
		if err != nil {
			return Evidence{}, err
		}
		projected["create_config"].(Object)["image"] = image
		containers[name] = projected
		services[name] = service
		ids[id] = true
	}
	for service, image := range targets {
		if images[service] == nil || image == "" {
			return Evidence{}, ErrEvidence
		}
	}
	observed := Object{"containers": containers}
	desired := recovery.NormalizeConfiguration(observed)
	for name, service := range services {
		if target, ok := targets[service]; ok {
			desired["containers"].(Object)[name].(Object)["create_config"].(Object)["image"] = target
		}
	}
	return engineAdmissionEvidence(m, Object{"mode": "docker_compose", "target": ref, "current_services": images}, snapshot, observed, desired, "compose_config", markers, proofs, key)
}
