package runtimeprobe

import (
	"context"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
)

// podmanRecoveryPreflight verifies the current recorded member, not the snapshot's historical member.
// Only reads the native service; neither a matching name nor matching labels prove membership alone.
func (e *Engine) podmanRecoveryPreflight(ctx context.Context, ref, snap, member map[string]any) (map[string]any, string, error) {
	if !strings.HasSuffix(e.target, "/libpod/version") || snap["deployment_environment_type"] != "podman" || !nativeContainerID.MatchString(text(member["container_id"])) {
		return nil, "", ErrResponse
	}
	inspect, err := e.inspectContainer(ctx, ref)
	if err != nil {
		return nil, "", err
	}
	if _, err = checkedContainer(inspect, ref, snap); err != nil {
		return nil, "", err
	}
	if err = checkPodmanMember(inspect, member); err != nil {
		return nil, "", err
	}
	id, err := recovery.CapturedEngineImage(snap)
	if err != nil {
		return nil, "", ErrResponse
	}
	local, err := e.localRecoveryImage(ctx, id)
	if err != nil {
		return nil, "", err
	}
	return inspect, local, nil
}

func checkPodmanMember(inspect, member map[string]any) error {
	if inspect["Id"] != member["container_id"] || strings.TrimLeft(text(inspect["Name"]), "/") != member["name"] || inspectNonempty(inspect["Pod"]) {
		return ErrResponse
	}
	if member["service"] != nil || member["project"] != nil || member["replica"] != nil || obj(inspect["Config"]) == nil {
		return ErrResponse
	}
	return checkPodmanMarkers(inspect, member)
}

func checkPodmanMarkers(inspect, member map[string]any) error {
	labels := obj(obj(inspect["Config"])["Labels"])
	expected := obj(member["markers"])
	for _, k := range []string{"releasetracker.io/managed-by", "releasetracker.io/target-id", "releasetracker.io/schema"} {
		want := text(expected[k])
		if want == "" {
			return ErrResponse
		}
		got := text(labels[k])
		switch member["marker_state"] {
		case "managed":
			if got != want {
				return ErrResponse
			}
		case "approved_unmanaged":
			if got != "" {
				return ErrResponse
			}
		default:
			return ErrResponse
		}
	}
	return nil
}
