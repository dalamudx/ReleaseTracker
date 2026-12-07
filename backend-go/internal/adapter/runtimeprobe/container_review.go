package runtimeprobe

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
)

// readContainerReview brackets the private snapshot with another target inspect. A recycled name or changed config cannot certify the first read.
func (e *Engine) readContainerReview(ctx context.Context, ref map[string]any) (map[string]any, error) {
	kind := "docker"
	var identity map[string]any
	if strings.HasSuffix(e.target, "/libpod/version") {
		kind = "podman"
	} else {
		id, err := e.DockerDaemonID(ctx)
		if err != nil {
			return nil, err
		}
		identity = map[string]any{"schema": json.Number("1"), "kind": kind, "daemon_id": id}
	}
	read := func() (map[string]any, error) {
		c, err := e.inspectContainer(ctx, ref)
		if err != nil {
			return nil, err
		}
		if _, err = currentContainer(c, ref); err != nil {
			return nil, err
		}
		image, err := e.containerImage(ctx, c)
		if err != nil {
			return nil, err
		}
		return engineReviewSnapshot(kind, c, image, identity)
	}
	first, err := read()
	if err != nil {
		return nil, err
	}
	second, err := read()
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(first, second) {
		return nil, ErrResponse
	}
	if identity != nil {
		if err = e.verifySnapshotDaemon(ctx, first); err != nil {
			return nil, err
		}
	}
	return first, nil
}
