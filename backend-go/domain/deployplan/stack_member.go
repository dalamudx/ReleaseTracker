package deployplan

import (
	"reflect"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
)

// StackMemberConfiguration separates the actual container state from overrides that survive a change of image. Both results are private HMAC inputs.
func StackMemberConfiguration(service string, spec, inspect, image Object) (Object, Object, error) {
	id, _ := inspect["Id"].(string)
	actualID, _ := inspect["Image"].(string)
	imageID, _ := image["Id"].(string)
	if imageID == "" {
		imageID, _ = image["ID"].(string)
	}
	config, ok := inspect["Config"].(Object)
	host, hasHost := inspect["HostConfig"].(Object)
	if service == "" || len(id) != 64 || !ok || !hasHost || canonicalImageID(actualID) == "" || canonicalImageID(actualID) != canonicalImageID(imageID) {
		return nil, nil, ErrEvidence
	}
	networks := Object{}
	settings, _ := inspect["NetworkSettings"].(Object)
	endpoints, ok := settings["Networks"].(Object)
	if !ok && settings["Networks"] != nil {
		return nil, nil, ErrEvidence
	}
	for name, v := range endpoints {
		ep, ok := v.(Object)
		if !ok {
			return nil, nil, ErrEvidence
		}
		a, ok := ep["Aliases"].([]any)
		if !ok && ep["Aliases"] != nil {
			return nil, nil, ErrEvidence
		}
		aliases := []string{}
		for _, v := range a {
			s, ok := v.(string)
			if !ok {
				return nil, nil, ErrEvidence
			}
			if s != id && s != id[:12] {
				aliases = append(aliases, s)
			}
		}
		slices.Sort(aliases)
		list := []any{}
		for _, s := range aliases {
			list = append(list, s)
		}
		networks[name] = Object{"aliases": list, "ipam": ep["IPAMConfig"], "links": ep["Links"]}
	}
	live := recovery.NormalizeConfiguration(Object{"service": service, "config": config, "host_config": host, "mounts": inspect["Mounts"], "networks": networks})
	projected := recovery.NormalizeConfiguration(live)
	cfg := projected["config"].(Object)
	delete(cfg, "Image")
	declared := func(key string) Object {
		if v, ok := spec[key].(Object); ok {
			return v
		}
		names := Object{}
		list, _ := spec[key].([]any)
		for _, v := range list {
			if s, ok := v.(string); ok {
				k, _, _ := strings.Cut(s, "=")
				names[k] = true
			}
		}
		return names
	}
	if h := cfg["Hostname"]; h == id || h == id[:12] {
		delete(cfg, "Hostname")
		env, _ := cfg["Env"].(Object)
		if _, set := declared("environment")["HOSTNAME"]; !set && env["HOSTNAME"] == h {
			delete(env, "HOSTNAME")
		}
	}
	defaults, ok := image["Config"].(Object)
	if !ok && image["Config"] != nil {
		return nil, nil, ErrEvidence
	}
	defaults = recovery.NormalizeConfiguration(defaults)
	for key, ck := range map[string]string{"Env": "environment", "Cmd": "command", "Entrypoint": "entrypoint", "User": "user", "WorkingDir": "working_dir", "Healthcheck": "healthcheck", "Labels": "labels", "ExposedPorts": "expose", "Volumes": "volumes", "StopSignal": "stop_signal"} {
		actual := cfg[key]
		base := defaults[key]
		if v, ok := actual.(Object); ok && (key == "Env" || key == "Labels") {
			explicit := declared(ck)
			inherited, _ := base.(Object)
			for name, val := range v {
				_, has := explicit[name]
				def, exists := inherited[name]
				if !has && exists && reflect.DeepEqual(val, def) {
					delete(v, name)
				}
			}
			if key == "Labels" {
				delete(v, "com.docker.compose.config-hash")
				delete(v, "com.docker.compose.image")
			}
			if len(v) == 0 {
				delete(cfg, key)
			}
		} else if _, set := spec[ck]; !set && reflect.DeepEqual(actual, base) {
			delete(cfg, key)
		}
	}
	return live, declaration(projected, "").(Object), nil
}
