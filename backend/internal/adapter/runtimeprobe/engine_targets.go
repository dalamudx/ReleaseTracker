package runtimeprobe

import (
	"context"
	"maps"
	"slices"
	"strings"
)

// ContainerTargets lists binding candidates; mixed replica images have no single display reference.
func (e *Engine) ContainerTargets(ctx context.Context, kind string) ([]map[string]any, error) {
	type service struct {
		replicas int
		images   map[string]bool
	}
	type project struct {
		dir      string
		files    []string
		services map[string]*service
	}
	out := []map[string]any{}
	projects := map[string]*project{}
	err := e.visitContainers(ctx, func(summary, c, labels map[string]any, podman bool) error {
		if !podman {
			merged := map[string]any{}
			maps.Copy(merged, obj(c["Labels"]))
			maps.Copy(merged, labels)
			labels = merged
		}
		name := text(labels["com.docker.compose.project"])
		if name == "" {
			name = text(labels["io.podman.compose.project"])
		}
		name = strings.TrimSpace(name)
		svc := strings.TrimSpace(text(labels["com.docker.compose.service"]))
		if (name == "" || svc == "") && podman && strings.TrimSpace(text(summary["Pod"])) != "" {
			return nil
		}
		image, err := e.containerImage(ctx, c)
		if err != nil {
			return err
		}
		if name == "" || svc == "" {
			id := text(c["Id"])
			n := strings.TrimPrefix(text(c["Name"]), "/")
			if n == "" {
				if names, ok := c["Names"].([]any); ok && len(names) > 0 {
					n = strings.TrimPrefix(text(names[0]), "/")
				}
			}
			display := n
			if display == "" {
				display = id
			}
			out = append(out, map[string]any{"deployment_environment_type": kind, "name": display, "target_ref": map[string]any{"mode": "container", "container_id": id, "container_name": n}, "image": image})
			return nil
		}
		p := projects[name]
		if p == nil {
			p = &project{services: map[string]*service{}}
			projects[name] = p
		}
		if p.dir == "" {
			p.dir = strings.TrimSpace(text(labels["com.docker.compose.project.working_dir"]))
		}
		if len(p.files) == 0 {
			for _, f := range strings.Split(text(labels["com.docker.compose.project.config_files"]), ",") {
				if f = strings.TrimSpace(f); f != "" {
					p.files = append(p.files, f)
				}
			}
		}
		s := p.services[svc]
		if s == nil {
			s = &service{images: map[string]bool{}}
			p.services[svc] = s
		}
		s.replicas++
		if image != "" {
			s.images[image] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(projects)) {
		p := projects[name]
		services := []map[string]any{}
		images := map[string]bool{}
		for _, key := range slices.Sorted(maps.Keys(p.services)) {
			s := p.services[key]
			row := map[string]any{"service": key, "replica_count": s.replicas}
			if len(s.images) == 1 {
				for image := range s.images {
					row["image"] = image
					images[image] = true
				}
			} else if len(s.images) > 1 {
				row["image"] = nil
			}
			services = append(services, row)
		}
		var image any
		if len(images) == 1 {
			for i := range images {
				image = i
			}
		}
		ref := map[string]any{"mode": "docker_compose", "project": name, "services": services, "service_count": len(services)}
		if p.dir != "" {
			ref["working_dir"] = p.dir
		}
		if len(p.files) > 0 {
			ref["config_files"] = p.files
		}
		out = append(out, map[string]any{"deployment_environment_type": kind, "name": name, "target_ref": ref, "image": image})
	}
	return out, nil
}
