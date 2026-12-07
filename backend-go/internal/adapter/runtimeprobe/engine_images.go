package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"strings"
)

// ContainerImage is a display reference, not an immutable image identity or a deployment target.
func (e *Engine) ContainerImage(ctx context.Context, ref map[string]any) (string, error) {
	container, err := e.inspectContainer(ctx, ref)
	if err != nil {
		return "", err
	}
	return e.containerImage(ctx, container)
}

func (e *Engine) inspectContainer(ctx context.Context, ref map[string]any) (map[string]any, error) {
	raw, err := e.inspectContainerRaw(ctx, ref)
	if err != nil {
		return nil, err
	}
	return decodeContainer(raw)
}

func (e *Engine) inspectContainerRaw(ctx context.Context, ref map[string]any) (json.RawMessage, error) {
	if ref["mode"] != "container" {
		return nil, ErrResponse
	}
	id := text(ref["container_id"])
	if id == "" {
		id = text(ref["container_name"])
	}
	if strings.TrimSpace(id) == "" {
		return nil, ErrResponse
	}
	base := strings.TrimSuffix(e.target, "/version")
	var raw json.RawMessage
	if err := e.getJSON(ctx, base+"/containers/"+url.PathEscape(id)+"/json", &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func decodeContainer(raw json.RawMessage) (map[string]any, error) {
	// Inspect limits may exceed the exact integer range of float64 and feed review fingerprints.
	var container map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&container) != nil || container == nil {
		return nil, ErrResponse
	}
	return container, nil
}

func (e *Engine) containerImage(ctx context.Context, container map[string]any) (string, error) {
	base := strings.TrimSuffix(e.target, "/version")
	for _, value := range []any{obj(container["Config"])["Image"], container["ImageName"]} {
		if image := text(value); strings.TrimSpace(image) != "" {
			return image, nil
		}
	}
	imageID := text(container["Image"])
	if strings.TrimSpace(imageID) == "" {
		return "", ErrResponse
	}
	var image struct {
		ID       string `json:"Id"`
		RepoTags []string
	}
	if err := e.getJSON(ctx, base+"/images/"+url.PathEscape(imageID)+"/json", &image); err != nil {
		return "", err
	}
	for _, tag := range image.RepoTags {
		if strings.TrimSpace(tag) != "" && tag != "<none>:<none>" {
			return tag, nil
		}
	}
	if strings.TrimSpace(image.ID) == "" {
		return "", ErrResponse
	}
	return image.ID, nil
}
