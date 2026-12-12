package deployplan

import (
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
)

const (
	stackWorkingDir  = "com.docker.compose.project.working_dir"
	stackConfigFiles = "com.docker.compose.project.config_files"
)

var stackProjectVersion = regexp.MustCompile(`^v[1-9][0-9]*$`)

// StackMemberPaths comes from the authenticated, identity-checked Portainer stack detail.
type StackMemberPaths struct {
	StackID                 int64
	ProjectPath, EntryPoint string
}

func (p StackMemberPaths) normalize(labels, spec, explicit, inherited Object) {
	// Only the observed Portainer BE on-disk layout is covered.
	if p.StackID <= 0 || p.ProjectPath != "/data/compose/"+strconv.FormatInt(p.StackID, 10) || p.EntryPoint != "docker-compose.yml" {
		return
	}
	for _, key := range []string{stackWorkingDir, stackConfigFiles} {
		if _, set := explicit[key]; set {
			return
		}
		if _, set := inherited[key]; set {
			return
		}
	}
	if _, set := spec["label_file"]; set {
		return
	}
	switch entries := spec["labels"].(type) {
	case nil, Object:
	case []any:
		for _, v := range entries {
			label, ok := v.(string)
			name, _, _ := strings.Cut(label, "=")
			if !ok || strings.Contains(name, "$") {
				return
			}
		}
	default:
		return
	}
	workdir, _ := labels[stackWorkingDir].(string)
	version, ok := strings.CutPrefix(workdir, p.ProjectPath+"/")
	if !ok || !stackProjectVersion.MatchString(version) || labels[stackConfigFiles] != workdir+"/"+p.EntryPoint {
		return
	}
	// A structured value cannot collide with a literal path in a Docker label.
	labels[stackWorkingDir] = Object{"portainer_versioned_path": p.ProjectPath}
	labels[stackConfigFiles] = Object{"portainer_versioned_path": p.ProjectPath + "/" + p.EntryPoint}
}

// StackMemberConfiguration separates the actual container state from overrides that survive a change of image. Both results are private HMAC inputs.
func StackMemberConfiguration(service string, spec, inspect, image Object, paths StackMemberPaths) (Object, Object, error) {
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
				// Check project paths as a pair, even if the image contains a matching label.
				if key == "Labels" && (name == stackWorkingDir || name == stackConfigFiles) {
					continue
				}
				_, has := explicit[name]
				def, exists := inherited[name]
				if !has && exists && reflect.DeepEqual(val, def) {
					delete(v, name)
				}
			}
			if key == "Labels" {
				paths.normalize(v, spec, explicit, inherited)
				delete(v, "com.docker.compose.config-hash")
				delete(v, "com.docker.compose.image")
				// Compose adds this transient predecessor name only when replacing a container.
				if _, set := explicit["com.docker.compose.replace"]; !set {
					delete(v, "com.docker.compose.replace")
				}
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
