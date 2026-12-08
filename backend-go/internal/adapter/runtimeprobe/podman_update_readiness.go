package runtimeprobe

import (
	"context"
	"reflect"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// ReadPodmanReplacement inspects only the recorded native ID. A tag or matching container name cannot stand in for the approved manifest.
func ReadPodmanReplacement(ctx context.Context, m runtimeconn.Material, point map[string]any) (map[string]any, error) {
	if m.Kind != "podman" {
		return nil, ErrWorkloadChanged
	}
	e, err := NewEngine(m)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	return e.readPodmanReplacement(ctx, point, "")
}
func (e *Engine) readPodmanReplacement(ctx context.Context, point map[string]any, pod string) (map[string]any, error) {
	cid, name := text(point["candidate_id"]), text(point["name"])
	repo, digest, ok := dockerUpdatePin(text(point["approved_image"]))
	if !ok || !nativeContainerID.MatchString(cid) || !nativeContainerID.MatchString(text(point["previous_id"])) || cid == point["previous_id"] || name == "" {
		return nil, ErrWorkloadChanged
	}
	ref := map[string]any{"mode": "container", "container_id": cid, "container_name": name}
	c, err := e.inspectContainer(ctx, ref)
	if err != nil {
		return nil, err
	}
	if _, err = currentContainer(c, ref); err != nil || pod == "" && inspectNonempty(c["Pod"]) || pod != "" && c["Pod"] != pod {
		return nil, ErrWorkloadChanged
	}
	row, err := stackBaselineMember(c)
	if err != nil {
		return nil, err
	}
	image, err := e.containerImage(ctx, c)
	if err != nil {
		return nil, err
	}
	owner := obj(point["owner"])
	if len(owner) != 4 || !reflect.DeepEqual(owner, row["markers"]) || image != point["target"] {
		return nil, ErrWorkloadChanged
	}
	id := strings.TrimPrefix(text(row["image_id"]), "sha256:")
	if !nativeContainerID.MatchString(id) {
		return nil, ErrWorkloadChanged
	}
	img, err := e.localImageRecord(ctx, "sha256:"+id)
	if err != nil {
		return nil, err
	}
	if strings.TrimPrefix(img.ID, "sha256:") != id || !img.HasRepositoryDigest(repo, digest) {
		return nil, ErrWorkloadChanged
	}
	row["image"], row["image_id"] = image, "sha256:"+id
	return row, nil
}
