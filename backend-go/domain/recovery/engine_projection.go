package recovery

import (
	"maps"
	"slices"
)

// ProjectEngineContainer is a private-data comparison input, never a public diff or write authorization.
func ProjectEngineContainer(snapshot Object) (Object, error) {
	config, ok := snapshot["create_config"].(Object)
	if !ok {
		return Object{"image": snapshot["image"]}, nil
	}
	config = maps.Clone(config)
	if evidence, _ := snapshot["recovery_evidence"].(Object); evidence != nil {
		if image, _ := evidence["image_id"].(string); image != "" {
			config["image"] = image
		}
	}
	networks, ok := snapshot["network_config"].(Object)
	if !ok && snapshot["network_config"] != nil {
		return nil, ErrReview
	}
	endpoints, ok := networks["endpoints"].(Object)
	if !ok && networks["endpoints"] != nil {
		return nil, ErrReview
	}
	id, _ := snapshot["container_id"].(string)
	out := Object{}
	for network, data := range endpoints {
		endpoint, ok := data.(Object)
		if !ok {
			return nil, ErrReview
		}
		options := Object{}
		for _, pair := range [][2]string{{"Aliases", "aliases"}, {"Links", "links"}} {
			list, ok := endpoint[pair[0]].([]any)
			if !ok && endpoint[pair[0]] != nil {
				return nil, ErrReview
			}
			var names []string
			for _, item := range list {
				name, ok := item.(string)
				if !ok {
					return nil, ErrReview
				}
				if pair[0] == "Links" || name != id && name != id[:min(len(id), 12)] {
					names = append(names, name)
				}
			}
			if len(names) > 0 {
				slices.Sort(names)
				values := make([]any, len(names))
				for i, name := range names {
					values[i] = name
				}
				options[pair[1]] = values
			}
		}
		ipam, ok := endpoint["IPAMConfig"].(Object)
		if !ok && endpoint["IPAMConfig"] != nil {
			return nil, ErrReview
		}
		for _, pair := range [][2]string{{"IPv4Address", "ipv4_address"}, {"IPv6Address", "ipv6_address"}} {
			if addr, ok := ipam[pair[0]].(string); ok && addr != "" {
				options[pair[1]] = addr
			}
		}
		out[network] = options
	}
	return NormalizeConfiguration(Object{"create_config": config, "networks": Object{"network_mode": networks["network_mode"], "endpoints": out}}), nil
}

func liveIdentity(live Object, uid any) Object {
	id := Object{"uid": uid, "members": []any{}}
	for _, key := range []string{"runtime_type", "mode", "container_id", "container_name", "pod_id", "endpoint_id", "stack_id", "stack_name", "engine_identity"} {
		id[key] = live[key]
	}
	return id
}

// MatchesPodmanMember binds the live comparison to the current recorded member, not a historical ID or a reusable name.
func (c Comparison) MatchesPodmanMember(id string) bool {
	return id != "" && c.identity["runtime_type"] == "podman" && c.identity["container_id"] == id
}

// CompareEngineContainer compares a single inspected container, not a missing target, pod or Compose group.
func CompareEngineContainer(live, saved Object) (Comparison, error) {
	kind, _ := saved["runtime_type"].(string)
	id, _ := live["container_id"].(string)
	if kind != "docker" && kind != "podman" || live["runtime_type"] != kind || id == "" {
		return Comparison{}, ErrReview
	}
	for _, snapshot := range []Object{live, saved} {
		if mode := snapshot["mode"]; mode != nil && mode != "container" || snapshot["snapshots"] != nil || kind == "podman" && snapshot["pod_id"] != nil && snapshot["pod_id"] != "" {
			return Comparison{}, ErrReview
		}
	}
	observed, err := ProjectEngineContainer(live)
	if err != nil {
		return Comparison{}, err
	}
	desired, err := ProjectEngineContainer(saved)
	if err != nil {
		return Comparison{}, err
	}
	return Comparison{liveIdentity(live, nil), observed, desired}, nil
}
