package runtimeprobe

import (
	"maps"
	"strings"
)

// podRelation captures native libpod metadata included in the released deployment-state HMAC.
func podRelation(c map[string]any) map[string]any {
	out := map[string]any{}
	for _, p := range [][2]string{{"Pod", "pod_id"}, {"PodName", "pod_name"}, {"PodInfraId", "pod_infra_id"}, {"InfraId", "pod_infra_id"}, {"PodInfraName", "pod_infra_name"}, {"InfraName", "pod_infra_name"}} {
		if s := strings.TrimSpace(text(c[p[0]])); s != "" && out[p[1]] == nil {
			out[p[1]] = s
		}
	}
	for _, k := range []string{"CreateInfra", "createInfra", "create_infra", "infra"} {
		if b, ok := c[k].(bool); ok {
			out["pod_create_infra"] = b
			break
		}
		switch strings.ToLower(strings.TrimSpace(text(c[k]))) {
		case "true", "yes", "1", "on":
			out["pod_create_infra"] = true
		case "false", "no", "0", "off":
			out["pod_create_infra"] = false
		}
		if out["pod_create_infra"] != nil {
			break
		}
	}
	if out["pod_create_infra"] == nil && out["pod_infra_id"] != nil {
		out["pod_create_infra"] = true
	}
	for _, k := range []string{"SharedNamespaces", "shared_namespaces", "sharedNamespaces", "Share", "share"} {
		v, ok := c[k]
		if !ok {
			continue
		}
		names := []any{}
		seen := map[string]bool{}
		add := func(s string) {
			s = strings.ToLower(strings.TrimSpace(s))
			if s != "" && !seen[s] {
				names = append(names, s)
				seen[s] = true
			}
		}
		switch x := v.(type) {
		case string:
			for _, s := range strings.Split(x, ",") {
				add(s)
			}
		case []any:
			for _, item := range x {
				add(text(item))
			}
		}
		out["pod_shared_namespaces"] = names
		break
	}
	return out
}

// podmanReviewConfig applies the native adapter's capture rules, not Docker create semantics.
func podmanReviewConfig(cfg, host map[string]any) error {
	for _, k := range []string{"_releasetracker_stdio", "masked_paths", "readonly_paths", "runtime"} {
		delete(cfg, k)
	}
	if limits, ok := cfg["ulimits"].([]any); ok {
		normalized := []any{}
		for _, raw := range limits {
			if item := maps.Clone(obj(raw)); item != nil {
				if n := strings.TrimSpace(text(item["Name"])); n != "" {
					item["Name"] = strings.ToLower(strings.TrimPrefix(n, "RLIMIT_"))
				}
				normalized = append(normalized, item)
			}
		}
		cfg["ulimits"] = normalized
	}
	if log := obj(host["LogConfig"]); log != nil {
		norm := map[string]any{}
		if typ := strings.TrimSpace(text(log["Type"])); typ != "" {
			norm["Type"] = typ
		}
		opts := maps.Clone(obj(log["Config"]))
		if opts == nil && log["Config"] == nil {
			opts = map[string]any{}
		}
		if tag := strings.TrimSpace(text(log["Tag"])); tag != "" {
			if opts == nil {
				return ErrResponse
			}
			nested := maps.Clone(obj(opts["options"]))
			if nested == nil && opts["options"] != nil {
				return ErrResponse
			}
			if nested == nil {
				nested = map[string]any{}
			}
			nested["tag"] = tag
			opts["options"] = nested
		}
		if opts != nil {
			norm["Config"] = opts
		}
		if len(norm) > 0 {
			cfg["log_config"] = norm
		}
	}
	binds, ok := host["Binds"].([]any)
	if !ok {
		return nil
	}
	dest := func(v string) string { return "/" + strings.TrimPrefix(strings.TrimSpace(v), "/") }
	volumes := map[string]any{}
	var native []any
	targets := map[string]bool{}
	for _, raw := range binds {
		p := strings.SplitN(text(raw), ":", 3)
		if len(p) < 2 || strings.TrimSpace(p[0]) == "" || strings.TrimSpace(p[1]) == "" {
			continue
		}
		target := dest(p[1])
		targets[target] = true
		var options []any
		if len(p) == 3 {
			for _, v := range strings.Split(p[2], ",") {
				if s := strings.TrimSpace(v); s != "" {
					options = append(options, s)
				}
			}
		}
		if strings.HasPrefix(p[0], "/") {
			m := map[string]any{"type": "bind", "source": p[0], "destination": target}
			if len(options) > 0 {
				m["options"] = options
			}
			for _, v := range options {
				switch v {
				case "ro":
					m["read_only"] = true
				case "Z", "z":
					m["relabel"] = v
				case "shared", "slave", "private", "rshared", "rslave", "rprivate":
					m["propagation"] = v
				}
			}
			native = append(native, m)
		} else {
			v := map[string]any{"bind": target}
			if len(options) > 0 {
				v["extended_mode"] = options
			} else {
				v["mode"] = "rw"
			}
			volumes[p[0]] = v
		}
	}
	delete(cfg, "volumes")
	if len(volumes) > 0 {
		cfg["volumes"] = volumes
	}
	var mounts []any
	existing, _ := cfg["mounts"].([]any)
	for _, raw := range existing {
		if !targets[dest(text(obj(raw)["Target"]))] {
			mounts = append(mounts, raw)
		}
	}
	mounts = append(mounts, native...)
	delete(cfg, "mounts")
	if len(mounts) > 0 {
		cfg["mounts"] = mounts
	}
	return nil
}
