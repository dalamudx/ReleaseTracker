package runtimeprobe

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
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

// SubmittedAutoPort never follows a container name or mutable image tag after submission.
func (e *Engine) SubmittedAutoPort(ctx context.Context, ref, submitted map[string]any) (string, int, error) {
	id := text(submitted["id"])
	name := strings.TrimPrefix(text(ref["container_name"]), "/")
	image := text(submitted["image_id"])
	if ref["mode"] != "container" || (name == "" && ref["container_id"] != id) || !nativeContainerID.MatchString(strings.TrimPrefix(image, "sha256:")) {
		return "", 0, ErrResponse
	}
	c, err := e.autoContainer(ctx, id)
	if err != nil {
		return "", 0, err
	}
	cfg, state := obj(c["Config"]), obj(c["State"])
	if strings.TrimPrefix(text(c["Image"]), "sha256:") != strings.TrimPrefix(image, "sha256:") || text(submitted["image"]) == "" || cfg["Image"] != submitted["image"] || (name != "" && strings.TrimPrefix(text(c["Name"]), "/") != name) || state["Running"] != true || state["Dead"] == true {
		return "", 0, ErrResponse
	}
	health := obj(state["Health"])
	if health == nil {
		health = obj(state["Healthcheck"])
	}
	check, _ := obj(cfg["Healthcheck"])["Test"].([]any)
	if health != nil && health["Status"] != "healthy" || health == nil && len(check) != 0 && check[0] != "NONE" {
		return "", 0, ErrResponse
	}
	if health == nil {
		before, ok := submitted["restart_count"].(json.Number)
		now, valid := c["RestartCount"].(json.Number)
		if !ok || !valid || now != before {
			return "", 0, ErrResponse
		}
	}
	mode, ports, err := engineAutoPorts(map[string][]map[string]any{"": {c}}, nil)
	if errors.Is(err, errAutoProbeTarget) {
		return "host_unresolvable", 0, nil
	}
	if len(ports) == 1 {
		return mode, ports[0], err
	}
	return mode, 0, err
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
