package runtimeprobe

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var dockerVolumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// An absent historical volume must not become a new empty volume at create time.
func recoveryVolumeNames(config map[string]any) ([]string, error) {
	if config == nil {
		return nil, ErrResponse
	}
	var names []string
	add := func(name string) error {
		if !dockerVolumeName.MatchString(name) {
			return ErrResponse
		}
		names = append(names, name)
		return nil
	}
	bind := func(src string) error {
		if strings.HasPrefix(src, "/") {
			return nil
		}
		return add(src)
	}
	switch v := config["volumes"].(type) {
	case nil:
	case map[string]any:
		for source := range v {
			if err := bind(source); err != nil {
				return nil, err
			}
		}
	case []any:
		for _, raw := range v {
			source, target, ok := strings.Cut(text(raw), ":")
			if !ok || !strings.HasPrefix(target, "/") {
				return nil, ErrResponse
			}
			if err := bind(source); err != nil {
				return nil, err
			}
		}
	default:
		return nil, ErrResponse
	}
	mounts, ok := config["mounts"].([]any)
	if !ok && config["mounts"] != nil {
		return nil, ErrResponse
	}
	for _, raw := range mounts {
		m := obj(raw)
		switch text(m["Type"]) {
		case "volume":
			if err := add(text(m["Source"])); err != nil {
				return nil, err
			}
		case "bind", "tmpfs", "npipe":
		default:
			return nil, ErrResponse
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

func (e *Engine) recoveryVolumes(ctx context.Context, snapshot map[string]any) error {
	names, err := recoveryVolumeNames(obj(snapshot["create_config"]))
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return nil
	}
	if err = e.verifySnapshotDaemon(ctx, snapshot); err != nil {
		return err
	}
	for _, name := range names {
		var vol struct{ Name string }
		if err = e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/volumes/"+url.PathEscape(name), &vol); err != nil {
			return err
		}
		if vol.Name != name {
			return ErrResponse
		}
	}
	return e.verifySnapshotDaemon(ctx, snapshot)
}
