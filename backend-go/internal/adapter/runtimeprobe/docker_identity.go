package runtimeprobe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

var daemonID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._-]{7,255}$`)

func dockerIdentityRoute(m runtimeconn.Material, socket string, tls bool) map[string]any {
	if !identityText(socket) {
		return nil
	}
	var credential int64
	if m.CredentialID != nil {
		credential = *m.CredentialID
		if credential < 1 {
			return nil
		}
	}
	version := ""
	if raw := m.Config["api_version"]; raw != nil {
		version = text(raw)
		if !identityText(version) {
			return nil
		}
	}
	return map[string]any{"socket": socket, "tls_verify": tls, "api_version": version, "credential_id": credential}
}

func identityText(s string) bool {
	return strings.TrimSpace(s) != "" && strings.IndexFunc(s, func(r rune) bool { return r < 32 }) < 0
}

// DockerDaemonID reads the identity used by released Docker snapshots, not native libpod snapshots.
func (e *Engine) DockerDaemonID(ctx context.Context) (string, error) {
	base := strings.TrimSuffix(e.target, "/version")
	if strings.HasSuffix(base, "/libpod") {
		return "", ErrResponse
	}
	var info map[string]any
	if err := e.getJSON(ctx, base+"/info", &info); err != nil {
		return "", err
	}
	const prefix = "podman-compat-v1:"
	_, buildah := info["BuildahVersion"]
	rootless, compat := info["Rootless"]
	if !buildah && !compat {
		id := text(info["ID"])
		if !daemonID.MatchString(id) || strings.HasPrefix(id, prefix) {
			return "", ErrResponse
		}
		return id, nil
	}
	var version map[string]any
	if err := e.getJSON(ctx, e.target, &version); err != nil {
		return "", err
	}
	components, _ := version["Components"].([]any)
	root := text(info["DockerRootDir"])
	_, boolean := rootless.(bool)
	if !slices.ContainsFunc(components, func(v any) bool { return obj(v)["Name"] == "Podman Engine" }) || !boolean || e.dockerRoute == nil || !strings.HasPrefix(root, "/") || root == "/" || slices.Contains(strings.Split(root, "/"), ".") || slices.Contains(strings.Split(root, "/"), "..") {
		return "", ErrResponse
	}
	for _, field := range []string{"Name", "DockerRootDir", "Driver", "OSType", "Architecture"} {
		if !identityText(text(info[field])) {
			return "", ErrResponse
		}
	}
	clean := path.Clean(root)
	if strings.HasPrefix(root, "//") && !strings.HasPrefix(root, "///") {
		clean = "/" + clean
	}
	raw, err := legacyjson.Compact(map[string]any{"connection": e.dockerRoute, "host": info["Name"], "storage_root": clean, "storage_driver": info["Driver"], "rootless": rootless, "os": info["OSType"], "architecture": info["Architecture"]})
	if err != nil {
		return "", ErrResponse
	}
	hash := sha256.Sum256([]byte(raw))
	return prefix + hex.EncodeToString(hash[:]), nil
}
