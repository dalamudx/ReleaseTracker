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
