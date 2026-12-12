package runtimeprobe

import (
	"encoding/json"
	"errors"
	"strings"
)

var ErrArtifactEvidence = errors.New("deployment_artifact_evidence_unavailable")

type workloadImageGroups map[string]map[string]string

func workloadArtifactGroups(spec recoveryObject) (workloadImageGroups, error) {
	pod := obj(obj(spec["template"])["spec"])
	groups := workloadImageGroups{}
	names := map[string]bool{}
	for _, group := range []string{"containers", "initContainers"} {
		raw, exists := pod[group]
		entries, ok := raw.([]any)
		if exists && !ok || group == "containers" && len(entries) == 0 {
			return nil, ErrArtifactEvidence
		}
		images := map[string]string{}
		for _, raw := range entries {
			entry := obj(raw)
			name, image := text(entry["name"]), text(entry["image"])
			if name == "" || image == "" || names[name] {
				return nil, ErrArtifactEvidence
			}
			names[name], images[name] = true, image
		}
		groups[group] = images
	}
	return groups, nil
}

// podArtifactImages follows controller ownership checks. A bare CRI/config ID cannot prove a pullable manifest.
func podArtifactImages(namespace string, pod recoveryObject, expected workloadImageGroups) (workloadImageGroups, error) {
	meta, spec, status := obj(pod["metadata"]), obj(pod["spec"]), obj(pod["status"])
	if meta["namespace"] != namespace || text(meta["uid"]) == "" || text(meta["resourceVersion"]) == "" || meta["deletionTimestamp"] != nil || status["phase"] != "Running" {
		return nil, ErrArtifactEvidence
	}
	ready := false
	conditions, _ := status["conditions"].([]any)
	for _, raw := range conditions {
		condition := obj(raw)
		ready = ready || condition["type"] == "Ready" && condition["status"] == "True"
	}
	if !ready {
		return nil, ErrArtifactEvidence
	}
	resolved := workloadImageGroups{}
	for _, group := range []string{"containers", "initContainers"} {
		entries, ok := spec[group].([]any)
		if !ok && spec[group] != nil {
			return nil, ErrArtifactEvidence
		}
		statusField := "containerStatuses"
		if group == "initContainers" {
			statusField = "initContainerStatuses"
		}
		statuses, ok := status[statusField].([]any)
		if !ok && status[statusField] != nil {
			return nil, ErrArtifactEvidence
		}
		if len(entries) != len(expected[group]) || len(statuses) != len(entries) {
			return nil, ErrArtifactEvidence
		}
		byName := map[string]recoveryObject{}
		for _, raw := range statuses {
			row := obj(raw)
			name := text(row["name"])
			if name == "" || byName[name] != nil || expected[group][name] == "" {
				return nil, ErrArtifactEvidence
			}
			byName[name] = row
		}
		images := map[string]string{}
		for _, raw := range entries {
			entry := obj(raw)
			name, original := text(entry["name"]), text(entry["image"])
			if name == "" || original == "" || images[name] != "" || expected[group][name] != original || byName[name] == nil {
				return nil, ErrArtifactEvidence
			}
			row := byName[name]
			state := obj(row["state"])
			if group == "containers" || entry["restartPolicy"] == "Always" {
				if obj(state["running"]) == nil || row["ready"] != true {
					return nil, ErrArtifactEvidence
				}
			} else if code, ok := obj(state["terminated"])["exitCode"]; !ok || code != json.Number("0") {
				return nil, ErrArtifactEvidence
			}
			image := original
			if !pinnedRecoveryImage(original) {
				image = strings.TrimPrefix(text(row["imageID"]), "docker-pullable://")
				if !pinnedRecoveryImage(image) || strings.Contains(image, "://") || imageRepository(image) != imageRepository(original) {
					return nil, ErrArtifactEvidence
				}
			}
			images[name] = image
		}
		resolved[group] = images
	}
	return resolved, nil
}
