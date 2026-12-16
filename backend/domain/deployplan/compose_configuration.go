package deployplan

import (
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"reflect"
)

// ComposeAdmissionEvidence projects private group configuration, proposing image changes only for selected services.
func ComposeAdmissionEvidence(m deployenv.Material, ref, snapshot Object, targets map[string]string, markers, proofs []Object, key []byte) (Evidence, error) {
	kind := m.Kind
	project, _ := ref["project"].(string)
	if ref["mode"] != "docker_compose" || len(targets) == 0 {
		return Evidence{}, ErrEvidence
	}
	members, ok := snapshot["snapshots"].([]any)
	if !ok || len(members) == 0 || project == "" || (kind != "docker" && kind != "podman") || snapshot["mode"] != "docker_compose" || snapshot["deployment_environment_type"] != kind || snapshot["project"] != project {
		return Evidence{}, ErrEvidence
	}
	containers := Object{}
	services := map[string]string{}
	images := Object{}
	ids := map[string]bool{}
	podBacked := false
	for _, item := range members {
		row, _ := item.(Object)
		name, _ := row["container_name"].(string)
		id, _ := row["container_id"].(string)
		service, _ := row["compose_service"].(string)
		image, _ := row["image"].(string)
		cfg, _ := row["create_config"].(Object)
		if row["deployment_environment_type"] != kind || row["compose_project"] != project || name == "" || containers[name] != nil || id == "" || ids[id] || service == "" || image == "" || cfg == nil || row["snapshots"] != nil {
			return Evidence{}, ErrEvidence
		}
		relation, _ := row["pod_relation_payload"].(Object)
		pod, validID := row["pod_id"].(string)
		if row["pod_id"] != nil && !validID || !reflect.DeepEqual(row["pod_id"], relation["pod_id"]) {
			return Evidence{}, ErrEvidence
		}
		if pod != "" {
			name, _ := row["pod_name"].(string)
			if kind != "podman" || name == "" || relation["pod_name"] != name {
				return Evidence{}, ErrEvidence
			}
			podBacked = true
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
	if podBacked {
		pod, err := recovery.ComposePodConfiguration(members)
		if err != nil {
			return Evidence{}, err
		}
		observed["pod"] = recovery.NormalizeConfiguration(pod)
	}
	desired := recovery.NormalizeConfiguration(observed)
	for name, service := range services {
		if target, ok := targets[service]; ok {
			desired["containers"].(Object)[name].(Object)["create_config"].(Object)["image"] = target
		}
	}
	return engineAdmissionEvidence(m, Object{"mode": "docker_compose", "target": ref, "current_services": images}, snapshot, observed, desired, "compose_config", markers, proofs, key)
}
