package runtimeprobe

import (
	"path"
	"reflect"
	"strings"
)

// Reuse live bind mounts only; a historical path is not proof of a currently mounted source.
func podmanComposeBinds(cfg, current map[string]any) ([]any, error) {
	raw, exists := cfg["mounts"]
	if !exists {
		return nil, nil
	}
	rows, ok := raw.([]any)
	if !ok || len(rows) == 0 || !reflect.DeepEqual(raw, current["mounts"]) {
		return nil, ErrWorkloadChanged
	}
	targets := map[string]bool{}
	for _, v := range obj(cfg["volumes"]) {
		targets[text(obj(v)["bind"])] = true
	}
	out := make([]any, 0, len(rows))
	for _, r := range rows {
		m := obj(r)
		src, dest := text(m["source"]), text(m["destination"])
		for _, p := range []string{src, dest} {
			if !path.IsAbs(p) || path.Clean(p) != p || p == "/" || strings.ContainsRune(p, 0) {
				return nil, ErrResponse
			}
		}
		if targets[dest] || m["type"] != "bind" {
			return nil, ErrResponse
		}
		targets[dest] = true
		mount := map[string]any{"type": "bind", "source": src, "destination": dest}
		want := map[string]any{"type": "bind", "source": src, "destination": dest}
		if options, exists := m["options"]; exists {
			opts, ok := options.([]any)
			if !ok || len(opts) == 0 {
				return nil, ErrResponse
			}
			for _, o := range opts {
				switch text(o) {
				case "ro":
					want["read_only"] = true
				case "rprivate", "private":
					want["propagation"] = o
				case "rw", "bind", "rbind", "nosuid", "nodev", "noexec":
				default:
					return nil, ErrResponse
				}
			}
			mount["options"], want["options"] = opts, opts
		}
		if !reflect.DeepEqual(m, want) {
			return nil, ErrResponse
		}
		out = append(out, mount)
	}
	return out, nil
}
