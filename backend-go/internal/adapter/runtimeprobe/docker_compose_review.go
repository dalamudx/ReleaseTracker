package runtimeprobe

import (
	"context"
	"path"
	"sort"
	"strings"
)

// dockerComposeReview captures an approval sample, not a restore payload.
func (e *Engine) dockerComposeReview(ctx context.Context, ref map[string]any) (map[string]any, error) {
	project := text(ref["project"])
	if ref["mode"] != "docker_compose" || strings.TrimSpace(project) == "" || strings.HasSuffix(e.target, "/libpod/version") {
		return nil, ErrResponse
	}
	daemon, err := e.DockerDaemonID(ctx)
	if err != nil {
		return nil, err
	}
	identity := map[string]any{"schema": 1, "kind": "docker", "daemon_id": daemon}
	var rows []map[string]any
	ids := map[string]bool{}
	names := map[string]bool{}
	images := map[string]string{}
	err = e.visitContainers(ctx, func(summary, c, labels map[string]any, _ bool) error {
		service := strings.TrimSpace(text(labels["com.docker.compose.service"]))
		if labels["com.docker.compose.project"] != project || service == "" {
			return nil
		}
		id := text(c["Id"])
		if !nativeContainerID.MatchString(id) || id != summary["Id"] || ids[id] {
			return ErrResponse
		}
		image, err := e.containerImage(ctx, c)
		if err != nil {
			return err
		}
		if prev, ok := images[service]; ok && prev != image {
			return ErrResponse
		}
		row, err := engineReviewSnapshot("docker", c, image, identity)
		if err != nil {
			return err
		}
		name := text(row["container_name"])
		if names[name] {
			return ErrResponse
		}
		ids[id], names[name], images[service] = true, true, image
		row["compose_project"], row["compose_service"] = project, service
		rows = append(rows, row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrResponse
	}
	for _, row := range rows {
		cfg := obj(row["create_config"])
		for _, field := range []string{"network_mode", "pid_mode", "ipc_mode"} {
			if id, ok := strings.CutPrefix(text(cfg[field]), "container:"); ok && ids[id] {
				return nil, ErrResponse
			}
		}
	}
	members := orderedComposeMembers(rows)
	end, err := e.DockerDaemonID(ctx)
	if err != nil {
		return nil, err
	}
	if end != daemon {
		return nil, ErrResponse
	}
	return map[string]any{"runtime_type": "docker", "mode": "docker_compose", "project": project, "engine_identity": identity, "snapshots": members}, nil
}

// The released adapter uses stable service/name order to break ties, and for the entire group on cycles.
func orderedComposeMembers(rows []map[string]any) []any {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a["compose_service"] != b["compose_service"] {
			return text(a["compose_service"]) < text(b["compose_service"])
		}
		return text(a["container_name"]) < text(b["container_name"])
	})
	keys := map[string][]int{}
	for i, row := range rows {
		for _, k := range []string{"compose_service", "container_name"} {
			name := text(row[k])
			keys[name] = append(keys[name], i)
		}
	}
	deps := make([]map[int]bool, len(rows))
	for i, row := range rows {
		d := map[int]bool{}
		add := func(ref string) {
			name, _, _ := strings.Cut(strings.TrimSpace(ref), ":")
			for _, j := range keys[strings.TrimSpace(path.Base(name))] {
				if i != j {
					d[j] = true
				}
			}
		}
		host := obj(row["host_config"])
		links, _ := host["Links"].([]any)
		for _, link := range links {
			add(text(link))
		}
		if ns, ok := strings.CutPrefix(text(host["NetworkMode"]), "container:"); ok {
			add(ns)
		}
		labels := obj(obj(row["create_config"])["labels"])
		v := text(labels["com.docker.compose.depends_on"])
		if v == "" {
			v = text(labels["io.podman.compose.depends_on"])
		}
		for _, ref := range strings.Split(v, ",") {
			if ref != "" {
				add(ref)
			}
		}
		deps[i] = d
	}
	ordered := make([]any, 0, len(rows))
	for len(ordered) < len(rows) {
		next := -1
		for i, d := range deps {
			if d != nil && len(d) == 0 {
				next = i
				break
			}
		}
		if next < 0 {
			ordered = ordered[:0]
			for _, row := range rows {
				ordered = append(ordered, row)
			}
			break
		}
		ordered = append(ordered, rows[next])
		deps[next] = nil
		for _, d := range deps {
			delete(d, next)
		}
	}
	return ordered
}
