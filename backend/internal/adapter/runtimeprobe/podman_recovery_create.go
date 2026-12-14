package runtimeprobe

import (
	"encoding/json"
	"strings"
)

func podmanStopSignal(raw any) (int64, error) {
	if n, ok := raw.(json.Number); ok {
		if value, err := n.Int64(); err == nil && value > 0 && value <= 64 {
			return value, nil
		}
	}
	// SpecGenerator takes a Linux signal number, even for named v5 inspect values.
	for n, name := range strings.Fields("HUP INT QUIT ILL TRAP ABRT BUS FPE KILL USR1 SEGV USR2 PIPE ALRM TERM STKFLT CHLD CONT STOP TSTP TTIN TTOU URG XCPU XFSZ VTALRM PROF WINCH IO PWR SYS") {
		if raw == "SIG"+name {
			return int64(n + 1), nil
		}
	}
	return 0, ErrResponse
}

// Render the libpod spec and reject settings we cannot faithfully replay.
func podmanRecoveryBody(snap map[string]any, id, cgroup string) (map[string]any, error) {
	cfg := obj(snap["create_config"])
	if cfg == nil || text(cfg["name"]) == "" || !strings.HasPrefix(id, "sha256:") || !nativeContainerID.MatchString(strings.TrimPrefix(id, "sha256:")) {
		return nil, ErrResponse
	}
	body := map[string]any{"image": id}
	resources := map[string]any{}
	memory := map[string]any{}
	cpu := map[string]any{}
	for k, v := range cfg {
		switch k {
		case "image":
			continue
		case "name", "hostname", "user", "command", "labels", "stop_timeout", "cap_drop", "cap_add", "shm_size":
			body[k] = v
		case "stop_signal":
			signal, err := podmanStopSignal(v)
			if err != nil {
				return nil, err
			}
			body[k] = signal
		case "tty":
			body["terminal"] = v
		case "stdin_open":
			body["stdin"] = v
		case "working_dir":
			body["work_dir"] = v
		case "read_only":
			body["read_only_filesystem"] = v
		case "healthcheck":
			body["healthconfig"] = v
		case "entrypoint":
			switch a := v.(type) {
			case string:
				// A legacy scalar does not preserve argv boundaries. Never guess by splitting it.
				if a == "" {
					body[k] = []any{}
					continue
				}
				if strings.ContainsAny(a, " \t\r\n") {
					return nil, ErrResponse
				}
				body[k] = []any{a}
			case []any:
				for _, arg := range a {
					if _, ok := arg.(string); !ok {
						return nil, ErrResponse
					}
				}
				body[k] = a
			default:
				return nil, ErrResponse
			}
		case "environment":
			list, ok := v.([]any)
			if !ok {
				return nil, ErrResponse
			}
			env := map[string]any{}
			for _, entry := range list {
				key, val, ok := strings.Cut(text(entry), "=")
				if !ok || key == "" || env[key] != nil {
					return nil, ErrResponse
				}
				env[key] = val
			}
			body["env"] = env
		case "network_mode", "pid_mode", "ipc_mode", "uts_mode":
			mode := text(v)
			switch mode {
			case "none", "private", "shareable", "bridge", "host":
			case "slirp4netns":
				if k != "network_mode" {
					return nil, ErrResponse
				}
			default:
				return nil, ErrResponse
			}
			dst := map[string]string{"network_mode": "netns", "pid_mode": "pidns", "ipc_mode": "ipcns", "uts_mode": "utsns"}[k]
			body[dst] = map[string]any{"nsmode": mode}
		case "ports":
			bridge := cfg["network_mode"] == "bridge" && len(obj(obj(snap["network_config"])["endpoints"])) > 0
			if !bridge && (snap["pod_id"] != nil || cfg["network_mode"] != "slirp4netns") {
				return nil, ErrResponse
			}
			mappings, err := podmanPublishedPorts(v)
			if err != nil {
				return nil, err
			}
			body["portmappings"] = mappings
		case "_releasetracker_exposed_ports":
			a, ok := v.([]any)
			if !ok {
				return nil, ErrResponse
			}
			ports := map[string]any{}
			for _, raw := range a {
				port, proto, ok := strings.Cut(text(raw), "/")
				if !ok || port == "" || proto == "" || ports[port] != nil {
					return nil, ErrResponse
				}
				ports[port] = proto
			}
			body["expose"] = ports
		case "restart_policy":
			p := obj(v)
			if text(p["Name"]) == "" {
				return nil, ErrResponse
			}
			body[k] = p["Name"]
			if n, ok := p["MaximumRetryCount"]; ok {
				body["restart_tries"] = n
			}
		case "log_config":
			log := obj(v)
			if text(log["Type"]) == "" || len(obj(log["Config"])) != 0 {
				return nil, ErrResponse
			}
			body["log_configuration"] = map[string]any{"driver": log["Type"]}
		case "nano_cpus":
			n, ok := v.(json.Number)
			nanos, err := n.Int64()
			if !ok || err != nil || nanos <= 0 {
				return nil, ErrResponse
			}
			// Libpod inspect also reports NanoCpus derived from the explicit period and quota.
			if cfg["cpu_period"] != nil || cfg["cpu_quota"] != nil {
				continue
			}
			// At the release's 100 ms period, 10,000 nanocpus are one microsecond of quota.
			quota, rem := nanos/10000, nanos%10000
			if rem > 5000 || rem == 5000 && quota%2 != 0 {
				quota++
			}
			if quota < 1000 {
				return nil, ErrResponse
			}
			cpu["period"], cpu["quota"] = int64(100000), quota
		case "cpu_period", "cpu_quota", "cpu_shares":
			n, ok := v.(json.Number)
			value, err := n.Int64()
			if !ok || err != nil {
				return nil, ErrResponse
			}
			switch k {
			case "cpu_period":
				if value < 1000 || value > 1000000 {
					return nil, ErrResponse
				}
			case "cpu_quota":
				if value != -1 && value < 1000 {
					return nil, ErrResponse
				}
			case "cpu_shares":
				if value < 2 || value > 262144 {
					return nil, ErrResponse
				}
			}
			cpu[strings.TrimPrefix(k, "cpu_")] = n
		case "pids_limit":
			resources["pids"] = map[string]any{"limit": v}
		case "mem_limit", "mem_reservation", "memswap_limit":
			n, ok := v.(json.Number)
			size, err := n.Int64()
			if !ok || err != nil || size <= 0 && !(k == "memswap_limit" && size == -1) {
				return nil, ErrResponse
			}
			field := map[string]string{"mem_limit": "limit", "mem_reservation": "reservation", "memswap_limit": "swap"}[k]
			memory[field] = n
		case "mem_swappiness":
			// Native inspect reports -1 when a memory limit has no swappiness override.
			if v == json.Number("-1") {
				continue
			}
			switch cgroup {
			case "v1":
				n, ok := v.(json.Number)
				swappiness, err := n.Int64()
				if !ok || err != nil || swappiness < 0 || swappiness > 100 {
					return nil, ErrResponse
				}
				memory["swappiness"] = n
			case "v2":
				if v != json.Number("0") {
					return nil, ErrResponse
				}
				// cgroup v2 reports this unset override as 0; passing it to crun fails.
			default:
				return nil, ErrResponse
			}
		case "volumes":
			volumes, err := podmanNamedVolumes(v)
			if err != nil {
				return nil, err
			}
			body["volumes"] = volumes
		case "ulimits":
			a, ok := v.([]any)
			if !ok {
				return nil, ErrResponse
			}
			limits := []any{}
			for _, raw := range a {
				item := obj(raw)
				if text(item["Name"]) == "" || item["Hard"] == nil || item["Soft"] == nil {
					return nil, ErrResponse
				}
				limits = append(limits, map[string]any{"type": item["Name"], "hard": item["Hard"], "soft": item["Soft"]})
			}
			body["r_limits"] = limits
		default:
			return nil, ErrResponse
		}
	}
	if len(cpu) > 0 {
		resources["cpu"] = cpu
	}
	if len(memory) != 0 {
		resources["memory"] = memory
	}
	if len(resources) > 0 {
		body["resource_limits"] = resources
	}
	return body, nil
}
