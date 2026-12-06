package recovery

import "strings"

// DockerSnapshotValidation checks only native single-container metadata. A changed ID needs a live name check.
func DockerSnapshotValidation(ref, snapshot Object) (string, error) {
	text := func(v any) string { s, _ := v.(string); return strings.TrimSpace(s) }
	name := func(v any) string { return strings.TrimLeft(text(v), "/") }
	if ref["mode"] != "container" || name(ref["container_name"]) == "" && text(ref["container_id"]) == "" {
		return "", ErrReview
	}
	if len(snapshot) == 0 {
		return "snapshot must be a non-empty dict", nil
	}
	if text(snapshot["image"]) == "" {
		return "snapshot.image must be a non-empty string", nil
	}
	if text(snapshot["container_id"]) == "" && text(snapshot["container_name"]) == "" {
		return "snapshot must include container_id or container_name", nil
	}
	if snapshot["runtime_type"] != "docker" {
		return "snapshot runtime_type does not match recovery runtime", nil
	}
	config, _ := snapshot["create_config"].(Object)
	saved, created := name(snapshot["container_name"]), name(config["name"])
	if saved != "" && created != "" && saved != created {
		return "snapshot create name does not match captured container name", nil
	}
	if saved == "" {
		saved = created
	}
	if target := name(ref["container_name"]); target != "" && saved != target {
		return "snapshot container name does not match recovery target", nil
	}
	if id := text(ref["container_id"]); id != "" && id != snapshot["container_id"] {
		return "", ErrReview
	}
	if len(config) == 0 {
		return "snapshot.create_config must be a non-empty dict", nil
	}
	if config["image"] != snapshot["image"] {
		return "snapshot.create_config.image must match snapshot.image", nil
	}
	return "", nil
}
