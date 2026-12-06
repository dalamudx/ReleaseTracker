package runtimeprobe

import (
	"context"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
)

// podmanRecoveryPreflight verifies the current recorded member, not the snapshot's historical member.
// Only reads the native service; neither a matching name nor matching labels prove membership alone.
func (e *Engine) podmanRecoveryPreflight(ctx context.Context, ref, snap, member map[string]any) (string, error) {
	if !strings.HasSuffix(e.target, "/libpod/version") || snap["runtime_type"] != "podman" || !nativeContainerID.MatchString(text(member["container_id"])) {
		return "", ErrResponse
	}
	inspect, err := e.inspectContainer(ctx, ref)
	if err != nil {
		return "", err
	}
	if _, err = checkedContainer(inspect, ref, snap); err != nil {
		return "", err
	}
	if inspect["Id"] != member["container_id"] || strings.TrimLeft(text(inspect["Name"]), "/") != member["name"] || inspectNonempty(inspect["Pod"]) {
		return "", ErrResponse
	}
	if member["service"] != nil || member["project"] != nil || member["replica"] != nil || obj(inspect["Config"]) == nil {
		return "", ErrResponse
	}
	labels := obj(obj(inspect["Config"])["Labels"])
	expected := obj(member["markers"])
	for _, k := range []string{"releasetracker.io/managed-by", "releasetracker.io/target-id", "releasetracker.io/schema"} {
		want := text(expected[k])
		if want == "" {
			return "", ErrResponse
		}
		got := text(labels[k])
		switch member["marker_state"] {
		case "managed":
			if got != want {
				return "", ErrResponse
			}
		case "approved_unmanaged":
			if got != "" {
				return "", ErrResponse
			}
		default:
			return "", ErrResponse
		}
	}
	id, err := recovery.CapturedEngineImage(snap)
	if err != nil {
		return "", ErrResponse
	}
	return e.localRecoveryImage(ctx, id)
}
