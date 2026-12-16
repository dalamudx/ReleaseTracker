package recovery

import "strings"

// ValidateDockerCompose checks stored metadata only. A valid snapshot still requires a live review.
func ValidateDockerCompose(ref, snap Object) string {
	return ValidateEngineCompose("docker", ref, snap)
}

func ValidateEngineCompose(runtime string, ref, snap Object) string {
	text := func(v any) string { s, _ := v.(string); return strings.TrimSpace(s) }
	switch {
	case len(snap) == 0:
		return "snapshot must be a non-empty dict"
	case snap["mode"] != "docker_compose":
		return "snapshot.mode must be docker_compose"
	case ref["mode"] != "docker_compose" || text(ref["project"]) == "":
		return "target_ref.project must be a non-empty string"
	case (runtime != "docker" && runtime != "podman") || snap["deployment_environment_type"] != runtime:
		return "snapshot deployment_environment_type does not match recovery runtime"
	case snap["project"] != text(ref["project"]):
		return "snapshot.project must match target_ref.project"
	case text(snap["image"]) == "":
		return "snapshot.image must be a non-empty string"
	}
	rows, _ := snap["snapshots"].([]any)
	if len(rows) == 0 {
		return "snapshot.snapshots must be a non-empty list"
	}
	lineage := map[string]Object{}
	if runtime == "podman" {
		b, _ := snap["podman_target_lineage"].(Object)
		members, _ := b["members"].([]any)
		if len(rows) != len(members) {
			return "compose snapshot members do not match recorded Podman lineage"
		}
		for _, v := range members {
			m, _ := v.(Object)
			id := text(m["container_id"])
			if id == "" || lineage[id] != nil {
				return "compose snapshot members do not match recorded Podman lineage"
			}
			lineage[id] = m
		}
	}
	for _, raw := range rows {
		row, _ := raw.(Object)
		cfg, _ := row["create_config"].(Object)
		switch {
		case len(row) == 0:
			return "compose snapshot entry must be a non-empty dict"
		case text(row["image"]) == "":
			return "compose snapshot entry image must be a non-empty string"
		case text(row["container_id"]) == "" && text(row["container_name"]) == "":
			return "compose snapshot entry must include container_id or container_name"
		case len(cfg) == 0:
			return "compose snapshot entry create_config must be a non-empty dict"
		case cfg["image"] != row["image"]:
			return "compose snapshot entry create_config.image must match image"
		}
		sub := Object{"mode": "container", "container_name": row["container_name"], "container_id": row["container_id"]}
		if msg, err := validateEngineMetadata(runtime, sub, row, false, true); err != nil || msg != "" {
			if msg != "" {
				return msg
			}
			return "compose snapshot container identity is invalid"
		}
		if runtime == "podman" {
			id := text(row["container_id"])
			m := lineage[id]
			name, service := text(row["container_name"]), text(row["compose_service"])
			if m == nil || name == "" || service == "" || m["name"] != name || m["service"] != service || m["project"] != snap["project"] || row["compose_project"] != snap["project"] {
				return "compose snapshot members do not match recorded Podman lineage"
			}
			delete(lineage, id)
		}
		if _, e := CapturedEngineImage(row); e != nil {
			return "compose snapshot lacks verified container recovery evidence"
		}
	}
	return ""
}
