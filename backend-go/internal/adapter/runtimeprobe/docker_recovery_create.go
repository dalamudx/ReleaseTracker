package runtimeprobe

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
)

// Prepare only from reviewed create_config. Never forward the opaque historical HostConfig.
func (e *Engine) dockerRecoveryCreate(ctx context.Context, ref, snap map[string]any, currentID string) (map[string]any, error) {
	if msg, err := recovery.EngineReviewMetadata("docker", ref, snap); err != nil || msg != "" {
		return nil, ErrResponse
	}
	id, err := e.recoveryImage(ctx, snap)
	if err != nil {
		return nil, err
	}
	return e.dockerReplacementBody(ctx, snap, id, currentID)
}

func (e *Engine) dockerReplacementBody(ctx context.Context, snap map[string]any, id, currentID string) (map[string]any, error) {
	if err := e.recoveryVolumes(ctx, snap); err != nil {
		return nil, err
	}
	body, err := dockerRecoveryBody(snap, id)
	if err != nil {
		return nil, err
	}
	for name, raw := range obj(obj(body["NetworkingConfig"])["EndpointsConfig"]) {
		id := text(obj(raw)["NetworkID"])
		var network dockerRecoveryNetwork
		if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/networks/"+id, &network); err != nil {
			return nil, err
		}
		if network.ID != id || network.Name != name {
			return nil, ErrResponse
		}
		if err := network.checkAvailable(obj(obj(raw)["IPAMConfig"]), currentID); err != nil {
			return nil, err
		}
	}
	return body, nil
}

func dockerRecoveryBody(snap map[string]any, id string) (map[string]any, error) {
	cfg := obj(snap["create_config"])
	if cfg == nil || cfg["auto_remove"] == true || !strings.HasPrefix(id, "sha256:") || !nativeContainerID.MatchString(strings.TrimPrefix(id, "sha256:")) {
		return nil, ErrResponse
	}
	body := map[string]any{"Image": id}
	host := map[string]any{}
	copyFields := func(dst map[string]any, keys map[string]string) {
		for native, key := range keys {
			if v, ok := cfg[key]; ok {
				dst[native] = v
			}
		}
	}
	copyFields(body, map[string]string{"User": "user", "WorkingDir": "working_dir", "Hostname": "hostname", "Domainname": "domainname", "StopSignal": "stop_signal", "Entrypoint": "entrypoint", "Cmd": "command", "Env": "environment", "Labels": "labels", "Healthcheck": "healthcheck", "Tty": "tty", "OpenStdin": "stdin_open", "StopTimeout": "stop_timeout"})
	for key, v := range obj(cfg["_releasetracker_stdio"]) {
		switch key {
		case "AttachStdin", "AttachStdout", "AttachStderr", "StdinOnce":
			if _, ok := v.(bool); !ok {
				return nil, ErrResponse
			}
			body[key] = v
		default:
			return nil, ErrResponse
		}
	}
	copyFields(host, dockerHostFields)
	copyFields(host, dockerLimitFields)
	copyFields(host, map[string]string{"Init": "init", "MaskedPaths": "masked_paths", "ReadonlyPaths": "readonly_paths", "RestartPolicy": "restart_policy", "Sysctls": "sysctls", "Mounts": "mounts"})
	exposed := map[string]any{}
	for port := range obj(cfg["ports"]) {
		exposed[port] = map[string]any{}
	}
	if ports, ok := cfg["_releasetracker_exposed_ports"].([]any); ok {
		for _, p := range ports {
			exposed[text(p)] = map[string]any{}
		}
	}
	if len(exposed) > 0 {
		body["ExposedPorts"] = exposed
	}
	bindings := map[string]any{}
	for port, raw := range obj(cfg["ports"]) {
		entries, ok := raw.([]any)
		if !ok || len(entries) == 0 {
			return nil, ErrResponse
		}
		if _, single := entries[0].(string); single {
			entries = []any{entries}
		}
		var list []any
		for _, rawPair := range entries {
			pair, ok := rawPair.([]any)
			if !ok || len(pair) != 2 {
				return nil, ErrResponse
			}
			ip, ok := pair[0].(string)
			n, num := pair[1].(json.Number)
			p, err := n.Int64()
			if !ok || !num || err != nil || p < 1 || p > 65535 {
				return nil, ErrResponse
			}
			list = append(list, map[string]any{"HostIp": ip, "HostPort": n.String()})
		}
		bindings[port] = list
	}
	if len(bindings) > 0 {
		host["PortBindings"] = bindings
	}
	switch v := cfg["volumes"].(type) {
	case []any:
		host["Binds"] = v
	case map[string]any:
		var binds []string
		for source, raw := range v {
			m := obj(raw)
			dest, mode := text(m["bind"]), text(m["mode"])
			if !strings.HasPrefix(dest, "/") || strings.ContainsAny(source+dest+mode, ":\x00") {
				return nil, ErrResponse
			}
			binds = append(binds, source+":"+dest+":"+mode)
		}
		slices.Sort(binds)
		items := make([]any, len(binds))
		for i, b := range binds {
			items[i] = b
		}
		host["Binds"] = items
	}
	net := obj(snap["network_config"])
	mode := text(host["NetworkMode"])
	if text(net["network_mode"]) != mode {
		return nil, ErrResponse
	}
	endpoints, ok := net["endpoints"].(map[string]any)
	if !ok && net["endpoints"] != nil || inspectNonempty(net["dropped_empty_network_count"]) {
		return nil, ErrResponse
	}
	switch mode {
	case "", "bridge", "default", "none", "host":
		for name, v := range endpoints {
			ep := obj(v)
			if ep == nil || (name != mode && !(mode == "default" && name == "bridge")) || inspectNonempty(ep["IPAMConfig"]) || inspectNonempty(ep["Links"]) || inspectNonempty(ep["Aliases"]) {
				return nil, ErrResponse
			}
		}
	default:
		if endpoints[mode] == nil {
			return nil, ErrResponse
		}
		settings := map[string]any{}
		seen := map[string]bool{}
		for name, raw := range endpoints {
			ep := obj(raw)
			netID := text(ep["NetworkID"])
			if !nativeContainerID.MatchString(netID) || seen[netID] || !dockerVolumeName.MatchString(name) || inspectNonempty(ep["Links"]) || inspectNonempty(ep["DriverOpts"]) || inspectNonempty(ep["GwPriority"]) {
				return nil, ErrResponse
			}
			seen[netID] = true
			options := map[string]any{"NetworkID": netID}
			addresses, err := dockerStaticAddresses(ep)
			if err != nil {
				return nil, err
			}
			if len(addresses) > 0 {
				options["IPAMConfig"] = addresses
			}
			aliases, ok := ep["Aliases"].([]any)
			if !ok && ep["Aliases"] != nil {
				return nil, ErrResponse
			}
			var names []string
			oldID := text(snap["container_id"])
			for _, raw := range aliases {
				alias := text(raw)
				if strings.TrimSpace(alias) == "" {
					return nil, ErrResponse
				}
				if alias != oldID && alias != oldID[:min(len(oldID), 12)] {
					names = append(names, alias)
				}
			}
			if len(names) > 0 {
				options["Aliases"] = names
			}
			settings[name] = options
		}
		body["NetworkingConfig"] = map[string]any{"EndpointsConfig": settings}
	}
	round, err := dockerCreateConfig(map[string]any{"Config": body}, host, text(cfg["image"]), text(cfg["name"]))
	if err != nil || !reflect.DeepEqual(round, cfg) {
		return nil, ErrResponse
	}
	body["HostConfig"] = host
	return body, nil
}
