package runtimeprobe

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
)

// Pull by approved manifest, then verify the native image record before allowing a create.
func (e *Engine) pullPodmanUpdateImage(ctx context.Context, pin string, permit func(context.Context) error) (string, error) {
	repo, digest, ok := dockerUpdatePin(pin)
	if !ok || permit == nil || !strings.HasSuffix(e.target, "/libpod/version") {
		return "", ErrResponse
	}
	query := url.Values{"reference": {pin}, "policy": {"always"}, "quiet": {"true"}}
	raw, err := e.recoveryWrite(ctx, permit, "POST", "/images/pull?"+query.Encode(), nil, 200)
	if err != nil {
		return "", err
	}
	var report struct {
		Images []string
		Error  string
	}
	if json.Unmarshal(raw, &report) != nil || report.Error != "" || len(report.Images) != 1 {
		return "", ErrResponse
	}
	id := strings.TrimPrefix(report.Images[0], "sha256:")
	if !nativeContainerID.MatchString(id) {
		return "", ErrResponse
	}
	record, err := e.localImageRecord(ctx, pin)
	if err != nil {
		return "", err
	}
	if strings.TrimPrefix(record.ID, "sha256:") != id || !record.HasRepositoryDigest(repo, digest) {
		return "", ErrResponse
	}
	return "sha256:" + id, nil
}
