package runtimeprobe

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

type containerSample struct {
	snapshot map[string]any
	evidence deployplan.Evidence
}

// Compare two complete samples: a recycled name, changed tag or changed configuration invalidates the read.
func (e *Engine) reviewContainer(ctx context.Context, ref map[string]any, capture func(inspect, snapshot map[string]any) (deployplan.Evidence, error)) (containerSample, error) {
	var zero containerSample
	kind := "docker"
	var identity map[string]any
	if strings.HasSuffix(e.target, "/libpod/version") {
		kind = "podman"
	} else {
		id, err := e.DockerDaemonID(ctx)
		if err != nil {
			return zero, err
		}
		identity = map[string]any{"schema": json.Number("1"), "kind": kind, "daemon_id": id}
	}
	read := func() (v containerSample, err error) {
		c, err := e.inspectContainer(ctx, ref)
		if err != nil {
			return
		}
		if _, err = currentContainer(c, ref); err != nil {
			return
		}
		image, err := e.containerImage(ctx, c)
		if err != nil {
			return
		}
		v.snapshot, err = engineReviewSnapshot(kind, c, image, identity)
		if err == nil {
			v.evidence, err = capture(c, v.snapshot)
		}
		return
	}
	first, err := read()
	if err != nil {
		return zero, err
	}
	second, err := read()
	if err != nil {
		return zero, err
	}
	if !reflect.DeepEqual(first, second) {
		return zero, ErrResponse
	}
	if identity != nil {
		if err = e.verifySnapshotDaemon(ctx, first.snapshot); err != nil {
			return zero, err
		}
	}
	return first, nil
}
