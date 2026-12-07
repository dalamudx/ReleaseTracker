package runtimeprobe

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

var errAutoProbeTarget = errors.New("host_unresolvable")

// ContainerAutoPorts reads the observed container by full native ID, never by its reusable name.
func (e *Engine) ContainerAutoPorts(ctx context.Context, id string) (string, []int, error) {
	c, err := e.autoContainer(ctx, id)
	if err != nil {
		return "", nil, err
	}
	return engineAutoPorts(map[string][]map[string]any{"": {c}}, nil)
}

func (e *Engine) autoContainer(ctx context.Context, id string) (map[string]any, error) {
	if !nativeContainerID.MatchString(id) {
		return nil, ErrResponse
	}
	c, err := e.inspectContainer(ctx, map[string]any{"mode": "container", "container_id": id})
	if err != nil {
		return nil, err
	}
	if c["Id"] != id {
		return nil, ErrResponse
	}
	return c, nil
}

// SubmittedAutoPorts checks only immutable submitted members of the selected services.
func (e *Engine) SubmittedAutoPorts(ctx context.Context, ref, groups map[string]any, services []string) (string, []int, error) {
	members := map[string][]map[string]any{}
	compose := ref["mode"] == "docker_compose"
	if !compose && ref["mode"] != "container" || len(services) == 0 {
		return "", nil, ErrResponse
	}
	base := strings.TrimSuffix(e.target, "/version")
	podman := strings.HasSuffix(base, "/libpod")
	for _, service := range services {
		rows, _ := groups[service].([]any)
		if len(rows) == 0 {
			return "", nil, ErrResponse
		}
		expected := map[string]map[string]any{}
		for _, r := range rows {
			row := obj(r)
			id := text(row["id"])
			if !nativeContainerID.MatchString(id) || expected[id] != nil {
				return "", nil, ErrResponse
			}
			expected[id] = row
		}
		if compose {
			project := text(ref["project"])
			if project == "" || service == "" {
				return "", nil, ErrResponse
			}
			filters, _ := json.Marshal(map[string][]string{"label": {"com.docker.compose.service=" + service}})
			var listed []struct{ ID string }
			if err := e.getJSON(ctx, base+"/containers/json?all=true&filters="+url.QueryEscape(string(filters)), &listed); err != nil {
				return "", nil, err
			}
			for _, c := range listed {
				ins, err := e.autoContainer(ctx, c.ID)
				if err != nil {
					return "", nil, err
				}
				labels := engineComposeLabels(ins, podman)
				owner := text(labels["com.docker.compose.project"])
				if owner == "" && podman {
					owner = text(labels["io.podman.compose.project"])
				}
				if owner != project || labels["com.docker.compose.service"] != service || strings.EqualFold(text(labels["com.docker.compose.oneoff"]), "true") {
					continue
				}
				if !healthySubmitted(ins, expected[c.ID]) {
					return "", nil, ErrResponse
				}
				delete(expected, c.ID)
				members[service] = append(members[service], ins)
			}
			if len(expected) != 0 {
				return "", nil, ErrResponse
			}
		} else {
			if service != "container" || len(expected) != 1 {
				return "", nil, ErrResponse
			}
			for id, row := range expected {
				name := strings.TrimPrefix(text(ref["container_name"]), "/")
				if name == "" && ref["container_id"] != id {
					return "", nil, ErrResponse
				}
				c, err := e.autoContainer(ctx, id)
				if err != nil {
					return "", nil, err
				}
				if !healthySubmitted(c, row) || name != "" && strings.TrimPrefix(text(c["Name"]), "/") != name {
					return "", nil, ErrResponse
				}
				members[service] = []map[string]any{c}
			}
		}
	}
	mode, ports, err := engineAutoPorts(members, services)
	if errors.Is(err, errAutoProbeTarget) {
		return "host_unresolvable", nil, nil
	}
	return mode, ports, err
}

func healthySubmitted(c, submitted map[string]any) bool {
	image := strings.TrimPrefix(text(submitted["image_id"]), "sha256:")
	cfg, state := obj(c["Config"]), obj(c["State"])
	if !nativeContainerID.MatchString(image) || strings.TrimPrefix(text(c["Image"]), "sha256:") != image || text(submitted["image"]) == "" || cfg["Image"] != submitted["image"] || state["Running"] != true || state["Dead"] == true {
		return false
	}
	health := obj(state["Health"])
	if health == nil {
		health = obj(state["Healthcheck"])
	}
	if health != nil {
		return health["Status"] == "healthy"
	}
	check, _ := obj(cfg["Healthcheck"])["Test"].([]any)
	before, ok := submitted["restart_count"].(json.Number)
	now, valid := c["RestartCount"].(json.Number)
	return (len(check) == 0 || check[0] == "NONE") && ok && valid && now == before
}

// engineAutoPorts selects a strategy from inspected members, not a health verdict.
// Native and fallback both require a separate successful native observation.
func engineAutoPorts(members map[string][]map[string]any, services []string) (string, []int, error) {
	selected := map[string][]map[string]any{}
	matched := map[string]bool{}
	allNative := true
	for name, replicas := range members {
		if len(services) != 0 && !slices.ContainsFunc(services, func(s string) bool { return strings.EqualFold(s, name) }) {
			continue
		}
		if len(replicas) == 0 {
			return "", nil, ErrResponse
		}
		hasNative := false
		for _, c := range replicas {
			state := obj(c["State"])
			if state == nil {
				return "", nil, ErrResponse
			}
			check := obj(obj(c["Config"])["Healthcheck"])
			test, _ := check["Test"].([]any)
			// Podman's --no-healthcheck leaves Test=["NONE"], not a native probe.
			hasNative = hasNative || obj(state["Health"]) != nil || check != nil && !(len(test) == 1 && test[0] == "NONE")
		}
		allNative = allNative && hasNative
		selected[name] = replicas
		matched[strings.ToLower(name)] = true
	}
	if len(selected) == 0 || slices.ContainsFunc(services, func(s string) bool { return !matched[strings.ToLower(s)] }) {
		return "", nil, ErrResponse
	}
	if allNative {
		return "runtime_native_healthcheck", nil, nil
	}
	var ports []int
	for _, name := range slices.Sorted(maps.Keys(selected)) {
		replicas := selected[name]
		if len(replicas) != 1 {
			return "host_port_tcp", nil, errAutoProbeTarget
		}
		network := obj(replicas[0]["NetworkSettings"])
		raw, present := network["Ports"]
		if !present || (raw != nil && obj(raw) == nil) {
			return "", nil, ErrResponse
		}
		port := 0
		for proto, raw := range obj(raw) {
			bindings, ok := raw.([]any)
			if !ok && raw != nil {
				return "", nil, ErrResponse
			}
			for _, b := range bindings {
				v := obj(b)["HostPort"]
				s := text(v)
				if n, ok := v.(json.Number); ok {
					s = n.String()
				}
				n, err := strconv.ParseUint(s, 10, 16)
				if err != nil || n == 0 {
					return "", nil, ErrResponse
				}
				if !strings.HasSuffix(proto, "/tcp") || (port != 0 && port != int(n)) {
					return "host_port_tcp", nil, errAutoProbeTarget
				}
				port = int(n)
			}
		}
		if port == 0 {
			continue
		}
		ports = append(ports, port)
	}
	if len(ports) < len(selected) {
		return "runtime_native_fallback", nil, nil
	}
	return "host_port_tcp", ports, nil
}
