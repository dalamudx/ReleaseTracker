package runtimeprobe

import (
	"context"
	"encoding/json"
	"strings"
)

// inspectDockerRecovery reads only the configured target, on the daemon recorded by the snapshot.
// This result is private inspect input, not a validated restore plan.
func (e *Engine) inspectDockerRecovery(ctx context.Context, ref, snapshot map[string]any) (map[string]any, error) {
	if ref["mode"] != "container" {
		return nil, ErrResponse
	}
	if err := e.verifySnapshotDaemon(ctx, snapshot); err != nil {
		return nil, err
	}
	container, err := e.inspectContainer(ctx, ref)
	if err != nil {
		return nil, err
	}
	if err := e.verifySnapshotDaemon(ctx, snapshot); err != nil {
		return nil, err
	}
	return checkedContainer(container, ref, snapshot)
}

func currentContainer(container, ref map[string]any) (map[string]any, error) {
	id := text(container["Id"])
	name := strings.TrimLeft(text(container["Name"]), "/")
	if !nativeContainerID.MatchString(id) || name == "" {
		return nil, ErrResponse
	}
	if target := text(ref["container_id"]); target != "" && !strings.HasPrefix(id, target) {
		return nil, ErrResponse
	}
	if target := strings.TrimLeft(text(ref["container_name"]), "/"); target != "" && target != name {
		return nil, ErrResponse
	}
	return container, nil
}

func checkedContainer(container, ref, snapshot map[string]any) (map[string]any, error) {
	if _, err := currentContainer(container, ref); err != nil {
		return nil, err
	}
	name := strings.TrimLeft(text(container["Name"]), "/")
	if target := text(ref["container_id"]); target != "" && target != text(snapshot["container_id"]) {
		saved := text(snapshot["container_name"])
		if saved == "" {
			saved = text(obj(snapshot["create_config"])["name"])
		}
		if name != strings.TrimLeft(strings.TrimSpace(saved), "/") {
			return nil, ErrResponse
		}
	}
	return container, nil
}

func (e *Engine) verifySnapshotDaemon(ctx context.Context, snapshot map[string]any) error {
	identity := obj(snapshot["engine_identity"])
	expected := text(identity["daemon_id"])
	if snapshot["deployment_environment_type"] != "docker" || !daemonID.MatchString(expected) || identity["kind"] != "docker" || len(identity) != 3 || identity["schema"] != json.Number("1") {
		return ErrResponse
	}
	id, err := e.DockerDaemonID(ctx)
	if err != nil {
		return err
	}
	if id != expected {
		return ErrResponse
	}
	return nil
}
