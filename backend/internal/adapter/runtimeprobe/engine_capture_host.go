package runtimeprobe

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// captureHostConfig preserves allocated port and volume identities from this inspect response.
// The caller must not use this partial capture as a configuration review or a restore payload.
func captureHostConfig(container map[string]any) (map[string]any, error) {
	host := maps.Clone(obj(container["HostConfig"]))
	if host == nil {
		return nil, ErrResponse
	}
	ports := obj(obj(container["NetworkSettings"])["Ports"])
	bindings := maps.Clone(obj(host["PortBindings"]))
	if bindings == nil {
		bindings = map[string]any{}
	}
	allocated := func(p any) bool {
		switch v := p.(type) {
		case string:
			return v != "" && v != "0"
		case json.Number:
			n, err := v.Int64()
			return err == nil && n > 0
		case float64:
			return v > 0
		}
		return false
	}
	for port, value := range bindings {
		list, ok := value.([]any)
		if !ok && value != nil {
			return nil, ErrResponse
		}
		entries := slices.Clone(list)
		for i, entry := range entries {
			binding := obj(entry)
			if binding == nil {
				return nil, ErrResponse
			}
			if allocated(binding["HostPort"]) {
				continue
			}
			addresses, _ := ports[port].([]any)
			idx := slices.IndexFunc(addresses, func(a any) bool {
				addr := obj(a)
				return allocated(addr["HostPort"]) && (text(binding["HostIp"]) == "" || text(binding["HostIp"]) == text(addr["HostIp"]))
			})
			if idx < 0 {
				return nil, ErrResponse
			}
			binding = maps.Clone(binding)
			binding["HostPort"] = obj(addresses[idx])["HostPort"]
			entries[i] = binding
		}
		if list != nil {
			bindings[port] = entries
		}
	}
	if host["PublishAllPorts"] == true {
		for port, v := range ports {
			a, _ := v.([]any)
			if _, exists := bindings[port]; !exists && len(a) > 0 {
				bindings[port] = a
			}
		}
	}
	if len(bindings) > 0 {
		host["PortBindings"] = bindings
	}
	actual := map[string]map[string]any{}
	var order []string
	mounted, _ := container["Mounts"].([]any)
	for _, raw := range mounted {
		m := obj(raw)
		if m == nil {
			continue
		}
		dest := text(m["Destination"])
		if _, found := actual[dest]; !found {
			order = append(order, dest)
		}
		actual[dest] = m
	}
	targets := map[string]bool{}
	binds, _ := host["Binds"].([]any)
	for _, bind := range binds {
		parts := strings.SplitN(text(bind), ":", 3)
		if len(parts) > 1 {
			targets[parts[1]] = true
		}
	}
	for dest := range obj(host["Tmpfs"]) {
		targets[dest] = true
	}
	explicit, ok := host["Mounts"].([]any)
	if !ok && host["Mounts"] != nil {
		return nil, ErrResponse
	}
	explicit = slices.Clone(explicit)
	for i, raw := range explicit {
		m := obj(raw)
		if m == nil {
			return nil, ErrResponse
		}
		dest := text(m["Target"])
		if dest == "" {
			dest = text(m["Destination"])
		}
		targets[dest] = true
		if m["Type"] == "volume" && text(m["Source"]) == "" {
			name := text(actual[dest]["Name"])
			if name == "" {
				return nil, ErrResponse
			}
			m = maps.Clone(m)
			m["Source"] = name
			explicit[i] = m
		}
	}
	for _, dest := range order {
		m := actual[dest]
		if m["Type"] != "volume" || targets[dest] {
			continue
		}
		name := text(m["Name"])
		if name == "" || dest == "" {
			return nil, ErrResponse
		}
		explicit = append(explicit, map[string]any{"Type": "volume", "Source": name, "Target": dest, "ReadOnly": m["RW"] == false})
	}
	if len(explicit) > 0 {
		host["Mounts"] = explicit
	}
	return host, nil
}
