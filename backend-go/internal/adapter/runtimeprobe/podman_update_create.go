package runtimeprobe

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

// Build a native create spec only for the pulled ID and the approved repository manifest.
func (e *Engine) podmanUpdateCreate(ctx context.Context, snap map[string]any, pin, pulledID string) (map[string]any, error) {
	repo, digest, ok := dockerUpdatePin(pin)
	if !ok || !pinnedDigest.MatchString(pulledID) || !strings.HasSuffix(e.target, "/libpod/version") || snap["runtime_type"] != "podman" {
		return nil, ErrResponse
	}
	var image struct {
		deployplan.SSHImageRecord
		Config json.RawMessage
	}
	if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/images/"+url.PathEscape(pin)+"/json", &image); err != nil {
		return nil, err
	}
	if !image.HasRepositoryDigest(repo, digest) || strings.TrimPrefix(image.ID, "sha256:") != strings.TrimPrefix(pulledID, "sha256:") {
		return nil, ErrWorkloadChanged
	}
	defaults, err := decodeContainer(image.Config)
	if err != nil {
		return nil, err
	}
	body, err := e.podmanReplacementBody(ctx, snap, pulledID)
	if err != nil {
		return nil, err
	}
	// Compare the native create options, not the old container's implicit image defaults.
	env := []any{}
	for key := range obj(body["env"]) {
		env = append(env, key)
	}
	reviewed := map[string]any{"Env": env, "ExposedPorts": body["expose"], "Labels": body["labels"], "Cmd": body["command"], "Entrypoint": body["entrypoint"], "WorkingDir": body["work_dir"], "User": body["user"], "Healthcheck": body["healthconfig"]}
	if err := checkDockerImageDefaults(reviewed, defaults); err != nil {
		return nil, err
	}
	return body, nil
}
