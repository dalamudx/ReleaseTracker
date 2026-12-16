package recovery

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// The released projection takes pod topology from the first dependency-ordered member,
// then merges the native create options of all members. This is not a pod create request.
func ComposePodConfiguration(members []any) (Object, error) {
	if len(members) == 0 {
		return nil, ErrReview
	}
	for _, raw := range members {
		r, _ := raw.(Object)
		cfg, _ := r["create_config"].(Object)
		id, _ := r["container_id"].(string)
		if cfg == nil || id == "" {
			return nil, ErrReview
		}
	}
	rel, _ := members[0].(Object)["pod_relation_payload"].(Object)
	infra, known := rel["pod_create_infra"].(bool)
	p := Object{"infra": infra}
	ns, hasNamespaces := rel["pod_shared_namespaces"].([]any)
	if !known {
		p["_releasetracker_defaulted_infra"] = true
	} else if !infra {
		p["no_infra"] = true
		if hasNamespaces && len(ns) == 0 {
			p["shared_namespaces"] = []any{}
		}
		return p, nil
	}
	networks := Object{}
	for _, raw := range members {
		row := raw.(Object)
		cfg := row["create_config"].(Object)
		if name, ok := cfg["hostname"].(string); ok && strings.TrimSpace(name) != "" && p["hostname"] == nil {
			p["hostname"] = strings.TrimSpace(name)
		}
		if n, ok := cfg["shm_size"].(json.Number); ok && p["shm_size"] == nil {
			i, err := n.Int64()
			if err != nil {
				return nil, ErrReview
			}
			if i > 0 {
				p["shm_size"] = n
			}
		}
		for _, key := range []string{"dns", "dns_search"} {
			if list, _ := cfg[key].([]any); len(list) > 0 && p[key] == nil {
				p[key] = list
			}
		}
		hosts, _ := p["hostadd"].([]any)
		switch h := cfg["extra_hosts"].(type) {
		case Object:
			for _, k := range slices.Sorted(maps.Keys(h)) {
				v, ok := h[k].(string)
				if ok && strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
					hosts = append(hosts, k+":"+v)
				}
			}
		case []any:
			for _, v := range h {
				s, ok := v.(string)
				if ok && strings.Contains(s, ":") {
					hosts = append(hosts, s)
				}
			}
		}
		if len(hosts) > 0 {
			p["hostadd"] = hosts
		}
		ports, _ := cfg["ports"].(Object)
		bindings, _ := p["portmappings"].([]any)
		for _, k := range slices.Sorted(maps.Keys(ports)) {
			num, proto, _ := strings.Cut(k, "/")
			port, err := strconv.Atoi(num)
			if err != nil {
				return nil, ErrReview
			}
			if proto == "" {
				proto = "tcp"
			}
			list, ok := ports[k].([]any)
			if !ok {
				return nil, ErrReview
			}
			if len(list) == 2 {
				if _, ok := list[0].(string); ok {
					list = []any{list}
				}
			}
			for _, v := range list {
				pair, ok := v.([]any)
				if !ok || len(pair) != 2 {
					return nil, ErrReview
				}
				ip, ok := pair[0].(string)
				n, numeric := pair[1].(json.Number)
				if !ok || !numeric {
					return nil, ErrReview
				}
				if _, err := n.Int64(); err != nil {
					return nil, ErrReview
				}
				binding := Object{"container_port": port, "protocol": proto, "host_port": n}
				if ip != "" {
					binding["host_ip"] = ip
				}
				bindings = append(bindings, binding)
			}
		}
		if len(bindings) > 0 {
			p["portmappings"] = bindings
		}
		netcfg, _ := row["network_config"].(Object)
		// A member's own bridge is already projected with its address policy, not shared by the pod.
		if row["deployment_environment_type"] == "podman" && netcfg["network_mode"] == "bridge" {
			continue
		}
		eps, _ := netcfg["endpoints"].(Object)
		id := row["container_id"].(string)
		for _, name := range slices.Sorted(maps.Keys(eps)) {
			ep, ok := eps[name].(Object)
			if !ok {
				return nil, ErrReview
			}
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			opts, _ := networks[name].(Object)
			if opts == nil {
				opts = Object{}
				networks[name] = opts
			}
			add := func(key, s string) {
				list, _ := opts[key].([]any)
				if !slices.Contains(list, any(s)) {
					opts[key] = append(list, s)
				}
			}
			aliases, _ := ep["Aliases"].([]any)
			for _, v := range aliases {
				s, ok := v.(string)
				s = strings.TrimSpace(s)
				if ok && s != "" && s != id && s != id[:min(12, len(id))] {
					add("aliases", s)
				}
			}
			ipam, _ := ep["IPAMConfig"].(Object)
			for _, keys := range [][2]string{{"IPv4Address", "IPAddress"}, {"IPv6Address", "GlobalIPv6Address"}} {
				s, _ := ipam[keys[0]].(string)
				if strings.TrimSpace(s) == "" {
					s, _ = ep[keys[1]].(string)
				}
				if strings.TrimSpace(s) != "" {
					add("static_ips", s)
				}
			}
		}
	}
	if len(networks) > 0 {
		share := "net"
		if hasNamespaces {
			names := make([]string, 0, len(ns))
			for _, v := range ns {
				s, ok := v.(string)
				if !ok {
					return nil, ErrReview
				}
				names = append(names, s)
			}
			share = strings.Join(names, ",")
		}
		p["share"], p["networks"] = share, networks
	}
	return p, nil
}
