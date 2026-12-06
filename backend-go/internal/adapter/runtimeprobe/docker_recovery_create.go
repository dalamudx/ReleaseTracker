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
func (e *Engine) dockerRecoveryCreate(ctx context.Context, ref, snap map[string]any) (map[string]any, error) {
	if msg, err := recovery.EngineSnapshotValidation("docker", ref, snap); err != nil || msg != "" {
		return nil, ErrResponse
	}
	id, err := e.recoveryImage(ctx, snap)
	if err != nil {
		return nil, err
	}
	if err = e.recoveryVolumes(ctx, snap); err != nil {
		return nil, err
	}
	return dockerRecoveryBody(snap, id)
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
	// The base request cannot restore static IPs or secondary networks by itself.
	net := obj(snap["network_config"])
	mode := text(host["NetworkMode"])
	if text(net["network_mode"]) != mode {
		return nil, ErrResponse
	}
	switch mode {
	case "", "bridge", "default", "none", "host":
	default:
		return nil, ErrResponse
	}
	for name, v := range obj(net["endpoints"]) {
		ep := obj(v)
		if (name != mode && !(mode == "default" && name == "bridge")) || inspectNonempty(ep["IPAMConfig"]) || inspectNonempty(ep["Links"]) || inspectNonempty(ep["Aliases"]) {
			return nil, ErrResponse
		}
	}
	round, err := dockerCreateConfig(map[string]any{"Config": body}, host, text(cfg["image"]), text(cfg["name"]))
	if err != nil || !reflect.DeepEqual(round, cfg) {
		return nil, ErrResponse
	}
	body["HostConfig"] = host
	return body, nil
}
