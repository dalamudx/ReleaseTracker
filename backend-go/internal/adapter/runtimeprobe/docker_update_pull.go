package runtimeprobe

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func dockerUpdatePin(pin string) (string, string, bool) {
	repo, digest, ok := strings.Cut(pin, "@")
	return repo, digest, ok && pinnedRecoveryImage(pin) && imageRepository(repo) == repo && !strings.ContainsAny(repo, "?#%\\") && !strings.Contains(repo, "://")
}

// Pull only the manifest selected by the task, never the tag currently in the registry.
func (e *Engine) pullDockerUpdateImage(ctx context.Context, snap map[string]any, pin string, permit func(context.Context) error) error {
	repo, digest, ok := dockerUpdatePin(pin)
	if !ok || permit == nil {
		return ErrResponse
	}
	if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
		return err
	}
	params := url.Values{"fromImage": {repo}, "tag": {digest}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(e.target, "/version")+"/images/create?"+params.Encode(), nil)
	if err != nil {
		return ErrResponse
	}
	if err := permit(ctx); err != nil {
		return err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ErrResponse
	}
	if err := dockerPullResult(resp.Body); err != nil {
		return err
	}
	return e.verifySnapshotDaemon(ctx, snap)
}

// Docker can report registry failures inside a successful HTTP streaming response.
func dockerPullResult(r io.Reader) error {
	lines := bufio.NewScanner(r)
	lines.Buffer(make([]byte, 4096), 1<<20)
	seen := false
	for lines.Scan() {
		var msg struct {
			Status, Error string
			ErrorDetail   json.RawMessage
		}
		if json.Unmarshal(lines.Bytes(), &msg) != nil || msg.Error != "" || len(msg.ErrorDetail) != 0 || msg.Status == "" {
			return ErrResponse
		}
		seen = true
	}
	if !seen || lines.Err() != nil {
		return ErrResponse
	}
	return nil
}
