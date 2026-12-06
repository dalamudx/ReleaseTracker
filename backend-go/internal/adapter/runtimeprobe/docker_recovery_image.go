package runtimeprobe

import (
	"context"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
)

// recoveryImage resolves only the captured local image on the recorded Docker daemon.
func (e *Engine) recoveryImage(ctx context.Context, snap map[string]any) (string, error) {
	id, err := recovery.CapturedEngineImage(snap)
	if err != nil {
		return "", ErrResponse
	}
	if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
		return "", err
	}
	if _, err = e.localRecoveryImage(ctx, id); err != nil {
		return "", err
	}
	if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
		return "", err
	}
	return id, nil
}

func (e *Engine) localRecoveryImage(ctx context.Context, id string) (string, error) {
	var result struct {
		ID string `json:"Id"`
	}
	if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/images/"+id+"/json", &result); err != nil {
		return "", err
	}
	if strings.TrimPrefix(result.ID, "sha256:") != strings.TrimPrefix(id, "sha256:") {
		return "", ErrResponse
	}
	return id, nil
}
