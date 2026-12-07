package runtimeprobe

import (
	"context"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// ReadDockerReplacement returns only the receipt-bound container on the original daemon.
func ReadDockerReplacement(ctx context.Context, m runtimeconn.Material, point map[string]any) (map[string]any, error) {
	if m.Kind != "docker" {
		return nil, ErrWorkloadChanged
	}
	e, err := NewEngine(m)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	return e.readDockerReplacement(ctx, point)
}

func (e *Engine) readDockerReplacement(ctx context.Context, point map[string]any) (map[string]any, error) {
	cid, daemon, name := text(point["candidate_id"]), text(point["engine_id"]), text(point["name"])
	repo, digest, ok := dockerUpdatePin(text(point["approved_image"]))
	if !ok || !nativeContainerID.MatchString(cid) || cid == point["previous_id"] || name == "" || !daemonID.MatchString(daemon) {
		return nil, ErrWorkloadChanged
	}
	verify := func() error {
		id, err := e.DockerDaemonID(ctx)
		if err != nil {
			return err
		}
		if id != daemon {
			return ErrWorkloadChanged
		}
		return nil
	}
	if err := verify(); err != nil {
		return nil, err
	}
	ref := map[string]any{"mode": "container", "container_id": cid, "container_name": name}
	c, err := e.inspectContainer(ctx, ref)
	if err != nil {
		return nil, err
	}
	if _, err = currentContainer(c, ref); err != nil {
		return nil, err
	}
	row, err := stackBaselineMember(c)
	if err != nil {
		return nil, err
	}
	owner := obj(point["owner"])
	if len(owner) != 4 || !reflect.DeepEqual(owner, row["markers"]) || row["image"] != point["target"] {
		return nil, ErrWorkloadChanged
	}
	img, err := e.localImageRecord(ctx, text(row["image_id"]))
	if err != nil {
		return nil, err
	}
	if !pinnedDigest.MatchString(img.ID) || img.ID != row["image_id"] || !img.HasRepositoryDigest(repo, digest) {
		return nil, ErrWorkloadChanged
	}
	if err := verify(); err != nil {
		return nil, err
	}
	return row, nil
}
