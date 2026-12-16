package recovery

import (
	"maps"
	"slices"
	"strings"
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
				// Libpod adds the configured hostname as an alias when replacing the original short ID.
				if pair[0] == "Aliases" && snapshot["deployment_environment_type"] == "podman" && networks["network_mode"] == "bridge" && name == config["hostname"] {
					continue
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
		if snapshot["deployment_environment_type"] == "podman" && networks["network_mode"] == "bridge" {
			policies, _ := networks["bridge_policies"].(Object)
			policy, _ := policies[network].(string)
			if policy == "" {
				policy = "observed"
				if networks["dynamic_bridge"] == true {
					policy = "dynamic"
				}
			}
			options["network_id"], options["address_policy"] = endpoint["NetworkID"], policy
			for _, field := range [][3]string{{"ipv4", "IPAddress", "ipv4_address"}, {"ipv6", "GlobalIPv6Address", "ipv6_address"}, {"mac", "MacAddress", "mac_address"}} {
				if addr, _ := endpoint[field[1]].(string); addr != "" && (policy == "observed" || strings.Contains(policy, field[0])) {
					options[field[2]] = addr
				}
			}
		}
		out[network] = options
	}
	return NormalizeConfiguration(Object{"create_config": config, "networks": Object{"network_mode": networks["network_mode"], "endpoints": out}}), nil
}

func pinsObservedAddresses(config Object) bool {
	networks, _ := config["networks"].(Object)
	endpoints, _ := networks["endpoints"].(Object)
	for _, raw := range endpoints {
		if ep, _ := raw.(Object); ep["address_policy"] == "observed" {
			return true
		}
	}
	containers, _ := config["containers"].(Object)
	for _, raw := range containers {
		if row, _ := raw.(Object); pinsObservedAddresses(row) {
			return true
		}
	}
	return false
}

func LiveIdentity(live Object, uid any) Object {
	id := Object{"uid": uid, "members": []any{}}
	for _, key := range []string{"deployment_environment_type", "mode", "container_id", "container_name", "pod_id", "endpoint_id", "stack_id", "stack_name", "engine_identity"} {
		id[key] = live[key]
	}
	return id
}

// MatchesPodmanMember binds the live comparison to the current recorded member, not a historical ID or a reusable name.
func (c Comparison) MatchesPodmanMember(id string) bool {
	return id != "" && c.identity["deployment_environment_type"] == "podman" && c.identity["container_id"] == id
}

// MatchesPodmanGroup checks the complete live membership against the current recorded generation.
func (c Comparison) MatchesPodmanGroup(recorded []Object) bool {
	members, _ := c.identity["members"].([]any)
	if c.identity["deployment_environment_type"] != "podman" || c.identity["mode"] != "docker_compose" || len(members) == 0 || len(members) != len(recorded) {
		return false
	}
	byID := map[string]string{}
	for _, v := range members {
		m, _ := v.(Object)
		id, _ := m["container_id"].(string)
		name, _ := m["container_name"].(string)
		if id == "" || name == "" || byID[id] != "" {
			return false
		}
		byID[id] = name
	}
	containers, _ := c.current["containers"].(Object)
	for _, r := range recorded {
		id, _ := r["container_id"].(string)
		name := byID[id]
		if name == "" || r["name"] != name {
			return false
		}
		delete(byID, id)
		row, _ := containers[name].(Object)
		cfg, _ := row["create_config"].(Object)
		labels, _ := cfg["labels"].(Object)
		project := labels["com.docker.compose.project"]
		if project == nil || project == "" {
			project = labels["io.podman.compose.project"]
		}
		if project != r["project"] || labels["com.docker.compose.service"] != r["service"] || PodmanReplicaSlot(labels, name) != r["replica"] {
			return false
		}
		if r["marker_state"] != "managed" && r["marker_state"] != "approved_unmanaged" {
			return false
		}
		markers, _ := r["markers"].(Object)
		for _, k := range []string{"releasetracker.io/managed-by", "releasetracker.io/target-id", "releasetracker.io/schema"} {
			want, _ := markers[k].(string)
			got, _ := labels[k].(string)
			if want == "" || r["marker_state"] == "managed" && got != want || r["marker_state"] == "approved_unmanaged" && got != "" {
				return false
			}
		}
	}
	return len(byID) == 0
}

// PodmanReplicaSlot follows the released Compose lineage rule for an unnumbered member.
func PodmanReplicaSlot(labels Object, name string) string {
	for _, key := range []string{"com.docker.compose.container-number", "io.podman.compose.container-number"} {
		if s, _ := labels[key].(string); s != "" {
			return s
		}
	}
	return name
}

// CompareEngineContainer compares a single inspected container, not a missing target, pod or Compose group.
func CompareEngineContainer(live, saved Object) (Comparison, error) {
	kind, _ := saved["deployment_environment_type"].(string)
	id, _ := live["container_id"].(string)
	if kind != "docker" && kind != "podman" || live["deployment_environment_type"] != kind || id == "" {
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
	return Comparison{LiveIdentity(live, nil), observed, desired}, nil
}
