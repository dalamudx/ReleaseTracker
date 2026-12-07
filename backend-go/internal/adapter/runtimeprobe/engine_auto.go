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
	if !nativeContainerID.MatchString(id) {
		return "", nil, ErrResponse
	}
	c, err := e.inspectContainer(ctx, map[string]any{"mode": "container", "container_id": id})
	if err != nil {
		return "", nil, err
	}
	if c["Id"] != id {
		return "", nil, ErrResponse
	}
	return engineAutoPorts(map[string][]map[string]any{"": {c}}, nil)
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
			hasNative = hasNative || obj(state["Health"]) != nil || obj(obj(c["Config"])["Healthcheck"]) != nil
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
