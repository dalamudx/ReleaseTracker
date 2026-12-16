package runtimeprobe

import (
	"context"
	"encoding/json"
	"path"
	"sort"
	"strings"
)

// composeReview captures an approval sample, never a restore payload. Unlike display reads,
// it inspects immutable IDs and does not fall back to a list summary or a reused name.
func (e *Engine) composeReview(ctx context.Context, ref map[string]any) (map[string]any, error) {
	project := text(ref["project"])
	if ref["mode"] != "docker_compose" || strings.TrimSpace(project) == "" {
		return nil, ErrResponse
	}
	base := strings.TrimSuffix(e.target, "/version")
	podman := strings.HasSuffix(base, "/libpod")
	kind := "docker"
	var identity map[string]any
	if podman {
		kind = "podman"
	} else {
		id, err := e.DockerDaemonID(ctx)
		if err != nil {
			return nil, err
		}
		identity = map[string]any{"schema": json.Number("1"), "kind": kind, "daemon_id": id}
	}
	var listed []struct{ ID string }
	if err := e.getJSON(ctx, base+"/containers/json?all=true", &listed); err != nil {
		return nil, err
	}
	var rows []map[string]any
	ids, names := map[string]bool{}, map[string]bool{}
	images := map[string]string{}
	for _, summary := range listed {
		id := summary.ID
		if !nativeContainerID.MatchString(id) {
			return nil, ErrResponse
		}
		c, err := e.inspectContainer(ctx, map[string]any{"mode": "container", "container_id": id})
		if err != nil {
			return nil, err
		}
		if c["Id"] != id || obj(c["Config"]) == nil {
			return nil, ErrResponse
		}
		labels := engineComposeLabels(c, podman)
		owner := text(labels["com.docker.compose.project"])
		if podman && owner == "" {
			owner = text(labels["io.podman.compose.project"])
		}
		service := strings.TrimSpace(text(labels["com.docker.compose.service"]))
		if owner != project || service == "" {
			continue
		}
		image, err := e.containerImage(ctx, c)
		if err != nil {
			return nil, err
		}
		if prev, ok := images[service]; ok && prev != image {
			return nil, ErrResponse
		}
		var relation map[string]any
		if podman {
			relation, err = e.composePodRelation(ctx, c, labels)
			if err != nil {
				return nil, err
			}
		}
		row, err := engineMemberReview(kind, c, image, identity, relation)
		if err != nil {
			return nil, err
		}
		name := text(row["container_name"])
		if name == "" || names[name] || ids[id] {
			return nil, ErrResponse
		}
		ids[id], names[name], images[service] = true, true, image
		row["compose_project"], row["compose_service"] = project, service
		rows = append(rows, row)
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
	snap := map[string]any{"mode": "docker_compose", "deployment_environment_type": kind, "project": project, "snapshots": orderedComposeMembers(rows)}
	if !podman {
		snap["engine_identity"] = identity
		if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
			return nil, err
		}
	}
	return snap, nil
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
