package runtimeprobe

import (
	"context"
	"maps"
	"sort"
	"strings"
)

// composePodRelation is evidence for a group review, not authorization to recreate a pod.
func (e *Engine) composePodRelation(ctx context.Context, c, labels map[string]any) (map[string]any, error) {
	if !strings.HasSuffix(e.target, "/libpod/version") {
		return nil, ErrResponse
	}
	relation := podRelation(c)
	id := text(relation["pod_id"])
	if id != "" {
		if !nativeContainerID.MatchString(id) {
			return nil, ErrResponse
		}
		var p map[string]any
		if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/pods/"+id+"/json", &p); err != nil {
			return nil, err
		}
		if p["Id"] != id || text(p["Name"]) == "" || relation["pod_name"] != nil && relation["pod_name"] != p["Name"] {
			return nil, ErrResponse
		}
		members, _ := p["Containers"].([]any)
		matched := false
		for _, raw := range members {
			member := obj(raw)
			if member["Id"] == c["Id"] && text(member["Name"]) == strings.TrimPrefix(text(c["Name"]), "/") {
				matched = true
				break
			}
		}
		if !matched {
			return nil, ErrResponse
		}
		maps.Copy(relation, podRelation(p))
		relation["pod_id"], relation["pod_name"] = id, p["Name"]
	} else if relation["pod_name"] != nil {
		return nil, ErrResponse
	}
	if relation["pod_name"] == nil {
		for _, key := range []string{"io.podman.compose.pod", "io.podman.compose.pod_name"} {
			if name := strings.TrimSpace(text(labels[key])); name != "" {
				relation["pod_name"] = name
				break
			}
		}
	}
	// libpod enumerates shared namespaces in arbitrary order, even for the same pod.
	if ns, ok := relation["pod_shared_namespaces"].([]any); ok {
		sort.Slice(ns, func(i, j int) bool { return ns[i].(string) < ns[j].(string) })
	}
	return relation, nil
}
