package recovery

import "strings"

// ValidateKubeSnapshot checks the released local preview contract, not live write authority.
func ValidateKubeSnapshot(ref, snapshot Object) string {
	if len(snapshot) == 0 {
		return "snapshot must be a non-empty dict"
	}
	if snapshot["mode"] != "kubernetes_workload" {
		return "snapshot.mode must be kubernetes_workload"
	}
	for _, field := range []string{"namespace", "kind", "name"} {
		value, ok := snapshot[field].(string)
		if !ok || strings.TrimSpace(value) == "" {
			return "snapshot." + field + " must be a non-empty string"
		}
		if value != ref[field] {
			return "snapshot." + field + " must match target_ref." + field
		}
	}
	workload, ok := snapshot["workload"].(Object)
	if !ok || len(workload) == 0 {
		return "snapshot.workload must be a non-empty dict"
	}
	containers, ok := snapshot["containers"].(Object)
	if !ok || len(containers) == 0 {
		return "snapshot.containers must be a non-empty dict"
	}
	for service, value := range containers {
		if strings.TrimSpace(service) == "" {
			return "snapshot.containers contains an invalid service"
		}
		image, ok := value.(string)
		if !ok || strings.TrimSpace(image) == "" {
			return "snapshot.containers contains an invalid image"
		}
	}
	return ""
}
