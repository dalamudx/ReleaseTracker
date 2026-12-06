package runtimeprobe

import (
	"maps"
	"strings"
)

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
