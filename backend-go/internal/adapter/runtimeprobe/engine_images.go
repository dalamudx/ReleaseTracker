package runtimeprobe

import (
	"context"
	"net/url"
	"strings"
)

// ContainerImage is a display reference, not an immutable image identity or a deployment target.
func (e *Engine) ContainerImage(ctx context.Context, ref map[string]any) (string, error) {
	if ref["mode"] != "container" {
		return "", ErrResponse
	}
	id := text(ref["container_id"])
	if id == "" {
		id = text(ref["container_name"])
	}
	if strings.TrimSpace(id) == "" {
		return "", ErrResponse
	}
	base := strings.TrimSuffix(e.target, "/version")
	var container map[string]any
	if err := e.getJSON(ctx, base+"/containers/"+url.PathEscape(id)+"/json", &container); err != nil {
		return "", err
	}
	return e.containerImage(ctx, container)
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
