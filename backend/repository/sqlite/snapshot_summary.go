package sqlite

import (
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
)

func snapshotImage(snap fields) any {
	for _, key := range []string{"image_at_capture", "image"} {
		if image := str(snap[key]); image != "" {
			return image
		}
	}
	if images, _ := snap["containers"].(fields); len(images) == 1 {
		for _, image := range images {
			return str(image)
		}
	}
	return nil
}

// Project only display coordinates, never container configs or release documents.
func snapshotSummary(item, data fields, runtime string, locked bool) {
	for _, key := range strings.Fields("note project stack_name namespace name release_name chart_name chart_version chart_digest app_version") {
		if value := str(data[key]); value != "" {
			item[key] = value
		}
	}
	images, pins := map[string]string{}, map[string]string{}
	add := func(name, image, pin string) {
		if name == "" || image == "" {
			return
		}
		images[name] = image
		if pin == "" {
			pin = image
		}
		if _, digest, ok := strings.Cut(pin, "@"); ok && strings.HasPrefix(digest, "sha256:") {
			pins[name] = digest
		}
	}
	evidence, _ := data["recovery_evidence"].(fields)
	valid := false
	switch runtime {
	case "kubernetes":
		if data["mode"] == "helm_release" {
			item["recovery_scope"] = "helm_configuration"
			valid = recovery.ValidateHelmSnapshot(data, data) == ""
			if valid {
				item["revision"] = data["revision"]
			}
			break
		}
		item["kind"] = str(data["kind"])
		item["recovery_scope"] = "container_images"
		workload, _ := data["workload"].(fields)
		meta, _ := workload["metadata"].(fields)
		if data["recovery_scope"] == "workload_spec" {
			item["recovery_scope"] = "workload_spec"
		}
		artifact, _ := data["artifact_evidence"].(fields)
		groups, _ := artifact["images"].(fields)
		resolved, _ := groups["containers"].(fields)
		containers, _ := data["containers"].(fields)
		for name, image := range containers {
			add(name, str(image), str(resolved[name]))
		}
		valid = str(meta["uid"]) != "" && len(pins) == len(containers) && recovery.ValidateKubeSnapshot(data, data) == ""
	case "ssh":
		if target, ok := data["target"].(fields); ok {
			item["project"] = str(target["project"])
		}
		item["recovery_scope"] = "ssh_services"
		if locked {
			item["recovery_scope"] = "ssh_files"
		}
		previous, _ := data["previous_images"].(fields)
		for name, image := range previous {
			add(name, str(image), "")
		}
		valid = locked || len(images) > 0
	case "portainer":
		item["recovery_scope"] = "stack_configuration"
		services, _ := evidence["services"].(fields)
		for name, member := range services {
			if data["stack_type"] == "standalone_replica" && name != data["replica_service"] {
				continue
			}
			row, _ := member.(fields)
			add(name, str(row["image"]), str(data["replica_pin"]))
		}
		valid = str(evidence["engine_id"]) != "" && len(images) > 0
	case "docker", "podman":
		if data["mode"] == "docker_compose" {
			item["recovery_scope"] = "compose_configuration"
			members, _ := data["snapshots"].([]any)
			for _, member := range members {
				row, _ := member.(fields)
				add(str(row["compose_service"]), str(row["image"]), "")
			}
			valid = len(images) > 0
		} else {
			item["recovery_scope"] = "container_configuration"
			add(str(data["container_name"]), str(data["image"]), "")
			_, err := recovery.CapturedEngineImage(data)
			valid = err == nil
		}
	}
	if len(images) > 0 {
		item["services"] = images
	}
	if len(pins) > 0 {
		item["image_digests"] = pins
	}
	if !valid {
		item["recovery_blocker"] = "missing_evidence"
	}
}
