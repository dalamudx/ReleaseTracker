package runtimeprobe

import (
	"maps"
	"path"
	"slices"
	"strings"
)

// Never turn a host path, anonymous volume or unsupported option into a new named volume.
func podmanNamedVolumes(raw any) ([]any, error) {
	volumes := obj(raw)
	if len(volumes) == 0 {
		return nil, ErrResponse
	}
	out := make([]any, 0, len(volumes))
	targets := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(volumes)) {
		m := obj(volumes[name])
		dest := text(m["bind"])
		if !dockerVolumeName.MatchString(name) || !path.IsAbs(dest) || path.Clean(dest) != dest || dest == "/" || strings.ContainsRune(dest, 0) || targets[dest] || len(m) != 2 {
			return nil, ErrResponse
		}
		targets[dest] = true
		opts, ok := m["extended_mode"].([]any)
		if !ok {
			opts = []any{m["mode"]}
		}
		if len(opts) == 0 {
			return nil, ErrResponse
		}
		for _, v := range opts {
			switch text(v) {
			case "ro", "rw", "nodev", "nosuid", "noexec", "rbind", "rprivate", "private":
			default:
				return nil, ErrResponse
			}
		}
		out = append(out, map[string]any{"Name": name, "Dest": dest, "Options": opts})
	}
	return out, nil
}
