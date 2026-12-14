package runtimeprobe

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
)

// Preflight a locally available approved manifest. A mutable tag alone never selects the create image.
func (e *Engine) dockerUpdateCreate(ctx context.Context, snap map[string]any, pin string) (map[string]any, error) {
	repo, digest, ok := dockerUpdatePin(pin)
	if !ok {
		return nil, ErrResponse
	}
	if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
		return nil, err
	}
	var record struct {
		deployplan.SSHImageRecord
		Config json.RawMessage
	}
	if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/images/"+url.PathEscape(pin)+"/json", &record); err != nil {
		return nil, err
	}
	if !record.HasRepositoryDigest(repo, digest) {
		return nil, ErrResponse
	}
	defaults, err := decodeContainer(record.Config)
	if err != nil {
		return nil, err
	}
	body, err := e.dockerReplacementBody(ctx, snap, record.ID, text(snap["container_id"]))
	if err != nil {
		return nil, err
	}
	if err := applyImageDefaults(body, defaults); err != nil {
		return nil, err
	}
	if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
		return nil, err
	}
	// Keep the repository identity on Config.Image without reintroducing the mutable tag.
	body["Image"] = pin
	return body, nil
}

// Only import new keys from the digest-verified image. Never replace a container override.
func mergeImageEnv(body, defaults map[string]any) error {
	seen := map[string]bool{}
	var env []any
	for _, source := range []map[string]any{body, defaults} {
		vars, ok := source["Env"].([]any)
		if !ok && source["Env"] != nil {
			return ErrResponse
		}
		keys := map[string]bool{}
		for _, raw := range vars {
			key, _, ok := strings.Cut(text(raw), "=")
			if !ok || key == "" || keys[key] || strings.ContainsRune(text(raw), 0) {
				return ErrResponse
			}
			keys[key] = true
			if !seen[key] {
				env = append(env, raw)
				seen[key] = true
			}
		}
	}
	if len(env) > 0 {
		body["Env"] = env
	}
	return nil
}

// Reject implicit changes except for verified additions to the environment.
func applyImageDefaults(body, defaults map[string]any) error {
	for _, field := range []string{"Entrypoint", "Cmd", "User", "WorkingDir", "Healthcheck", "StopSignal"} {
		if inspectNonempty(defaults[field]) && !inspectNonempty(body[field]) {
			return ErrResponse
		}
	}
	for _, field := range []string{"Interval", "Timeout", "Retries", "StartPeriod", "StartInterval"} {
		if inspectNonempty(obj(defaults["Healthcheck"])[field]) && !inspectNonempty(obj(body["Healthcheck"])[field]) {
			return ErrResponse
		}
	}
	for _, key := range []string{"Labels", "ExposedPorts"} {
		for k := range obj(defaults[key]) {
			if _, ok := obj(body[key])[k]; !ok {
				return ErrResponse
			}
		}
	}
	host := obj(body["HostConfig"])
	mounts, _ := host["Mounts"].([]any)
	binds, _ := host["Binds"].([]any)
	targets := map[string]bool{}
	for _, raw := range mounts {
		targets[text(obj(raw)["Target"])] = true
	}
	for _, raw := range binds {
		parts := strings.Split(text(raw), ":")
		if len(parts) < 2 {
			return ErrResponse
		}
		targets[parts[1]] = true
	}
	for path := range obj(host["Tmpfs"]) {
		targets[path] = true
	}
	for path := range obj(defaults["Volumes"]) {
		if !targets[path] {
			return ErrResponse
		}
	}
	return mergeImageEnv(body, defaults)
}
