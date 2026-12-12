package sshruntime

import (
	"encoding/json"
	"maps"
	"slices"
)

func replicaCount(service map[string]any) (int, error) {
	v, ok := service["scale"]
	if !ok {
		d, _ := service["deploy"].(map[string]any)
		v, ok = d["replicas"]
	}
	if !ok {
		return 1, nil
	}
	n, ok := v.(json.Number)
	if !ok {
		return 0, errProject
	}
	count, e := n.Int64()
	if e != nil || count < 1 || count > 64 {
		return 0, errProject
	}
	return int(count), nil
}

// Match the released observer's baseline, excluding native health output and all unrelated services.
func captureNativeBaseline(engine, project string, rendered map[string]any, names []string, read func([]string) (string, error)) (map[string]any, error) {
	if len(names) == 0 {
		return nil, errProject
	}
	sv, _ := rendered["services"].(map[string]any)
	groups, counts, images := map[string]any{}, map[string]any{}, map[string]any{}
	for _, name := range names {
		if !serviceName.MatchString(name) {
			return nil, errProject
		}
		if _, dup := groups[name]; dup {
			return nil, errProject
		}
		service, _ := sv[name].(map[string]any)
		image, _ := service["image"].(string)
		if !imageName.MatchString(image) || len(image) > 2048 {
			return nil, errImagePlan
		}
		count, e := replicaCount(service)
		if e != nil {
			return nil, e
		}
		counts[name] = count
		images[name] = image
		ids, e := serviceContainerIDs(engine, project, name, read)
		if e != nil {
			return nil, e
		}
		rows := []any{}
		for _, id := range slices.Sorted(maps.Keys(ids)) {
			c, e := inspectServiceContainer(engine, project, name, id, read)
			if e != nil {
				return nil, e
			}
			test := c.Config.Healthcheck.Test
			var restarts any
			if c.RestartCount != nil {
				restarts = *c.RestartCount
			}
			rows = append(rows, map[string]any{"id": id, "image_id": c.Image, "image": c.Config.Image, "state": c.safeState, "restart_count": restarts, "healthcheck_configured": len(test) > 0 && test[0] != "NONE"})
		}
		groups[name] = rows
	}
	return map[string]any{"kind": "ssh_compose", "containers": groups, "counts": counts, "images": images}, nil
}
