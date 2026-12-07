package runtimeprobe

import (
	"context"
	"net/url"
	"strings"
)

// ComposeImages reads display references for the project, not deployment authorization.
func (e *Engine) ComposeImages(ctx context.Context, ref map[string]any) (map[string]string, error) {
	project := text(ref["project"])
	if ref["mode"] != "docker_compose" || strings.TrimSpace(project) == "" {
		return nil, ErrResponse
	}
	result := map[string]string{}
	err := e.visitContainers(ctx, func(_, container, labels map[string]any, podman bool) error {
		labelProject := text(labels["com.docker.compose.project"])
		if podman && labelProject == "" {
			labelProject = text(labels["io.podman.compose.project"])
		}
		service := strings.TrimSpace(text(labels["com.docker.compose.service"]))
		if labelProject != project || service == "" {
			return nil
		}
		image, err := e.containerImage(ctx, container)
		if err != nil {
			return err
		}
		if previous, ok := result[service]; ok && previous != image {
			return ErrResponse
		}
		result[service] = image
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (e *Engine) visitContainers(ctx context.Context, visit func(summary, container, labels map[string]any, podman bool) error) error {
	base := strings.TrimSuffix(e.target, "/version")
	podman := strings.HasSuffix(base, "/libpod")
	var listed []map[string]any
	if err := e.getJSON(ctx, base+"/containers/json?all=true", &listed); err != nil {
		return err
	}
	for _, summary := range listed {
		identifiers := []string{text(summary["Id"])}
		name := text(summary["Name"])
		if names, ok := summary["Names"].([]any); name == "" && ok && len(names) > 0 {
			name = text(names[0])
		}
		if podman {
			identifiers = append(identifiers, strings.TrimPrefix(name, "/"))
		}
		inspect := func(id string) (map[string]any, error) {
			if strings.TrimSpace(id) == "" {
				return nil, ErrResponse
			}
			var c map[string]any
			err := e.getJSON(ctx, base+"/containers/"+url.PathEscape(strings.TrimSpace(id))+"/json", &c)
			return c, err
		}
		container := summary
		for _, id := range identifiers {
			full, err := inspect(id)
			if err == nil {
				container = full
				break
			}
			if !podman {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		labels := engineComposeLabels(container, podman)
		if podman && !engineComposeIdentity(labels) {
			for _, id := range identifiers {
				full, err := inspect(id)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err == nil {
					found := engineComposeLabels(full, true)
					if engineComposeIdentity(found) {
						labels = found
						break
					}
				}
			}
		}
		if err := visit(summary, container, labels, podman); err != nil {
			return err
		}
	}
	return nil
}

func engineComposeLabels(container map[string]any, podman bool) map[string]any {
	config := obj(container["Config"])
	if !podman {
		return obj(config["Labels"])
	}
	labels := obj(container["labels"])
	if len(labels) == 0 {
		labels = obj(container["Labels"])
	}
	configured := obj(config["Labels"])
	if len(configured) == 0 {
		configured = obj(config["labels"])
	}
	result := map[string]any{}
	for _, source := range []map[string]any{labels, configured} {
		for key, value := range source {
			if _, ok := value.(string); ok {
				result[key] = value
			}
		}
	}
	return result
}

func engineComposeIdentity(labels map[string]any) bool {
	project := text(labels["com.docker.compose.project"])
	if project == "" {
		project = text(labels["io.podman.compose.project"])
	}
	return strings.TrimSpace(project) != "" && strings.TrimSpace(text(labels["com.docker.compose.service"])) != ""
}
