package runtimeprobe

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"strings"
)

// recoveryImage resolves only the captured local image, never its tag or a registry fallback.
func (e *Engine) recoveryImage(ctx context.Context, snap map[string]any) (string, error) {
	id, err := recovery.CapturedDockerImage(snap)
	if err != nil {
		return "", ErrResponse
	}
	if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
		return "", err
	}
	var result struct {
		ID string `json:"Id"`
	}
	if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/images/"+id+"/json", &result); err != nil {
		return "", err
	}
	if strings.TrimPrefix(result.ID, "sha256:") != strings.TrimPrefix(id, "sha256:") {
		return "", ErrResponse
	}
	if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
		return "", err
	}
	return id, nil
}
