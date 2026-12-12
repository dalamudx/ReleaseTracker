package runtimeprobe

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

var dockerHostFields = map[string]string{
	"Privileged":           "privileged",
	"ReadonlyRootfs":       "read_only",
	"AutoRemove":           "auto_remove",
	"PublishAllPorts":      "publish_all_ports",
	"DnsOptions":           "dns_opt",
	"CpusetCpus":           "cpuset_cpus",
	"CpusetMems":           "cpuset_mems",
	"MemorySwap":           "memswap_limit",
	"MemorySwappiness":     "mem_swappiness",
	"OomKillDisable":       "oom_kill_disable",
	"OomScoreAdj":          "oom_score_adj",
	"PidMode":              "pid_mode",
	"IpcMode":              "ipc_mode",
	"UsernsMode":           "userns_mode",
	"UTSMode":              "uts_mode",
	"CgroupParent":         "cgroup_parent",
	"CgroupnsMode":         "cgroupns",
	"Runtime":              "runtime",
	"VolumesFrom":          "volumes_from",
	"Links":                "links",
	"GroupAdd":             "group_add",
	"StorageOpt":           "storage_opt",
	"DeviceRequests":       "device_requests",
	"DeviceCgroupRules":    "device_cgroup_rules",
	"BlkioWeight":          "blkio_weight",
	"BlkioWeightDevice":    "blkio_weight_device",
	"BlkioDeviceReadBps":   "device_read_bps",
	"BlkioDeviceWriteBps":  "device_write_bps",
	"BlkioDeviceReadIOps":  "device_read_iops",
	"BlkioDeviceWriteIOps": "device_write_iops",
	"CpuRealtimePeriod":    "cpu_rt_period",
	"CpuRealtimeRuntime":   "cpu_rt_runtime",
	"CpuCount":             "cpu_count",
	"CpuPercent":           "cpu_percent",
	"Isolation":            "isolation",
	"NetworkMode":          "network_mode",
	"ExtraHosts":           "extra_hosts",
	"Dns":                  "dns",
	"DnsSearch":            "dns_search",
	"Tmpfs":                "tmpfs",
	"Ulimits":              "ulimits",
	"SecurityOpt":          "security_opt",
	"CapAdd":               "cap_add",
	"CapDrop":              "cap_drop",
	"Devices":              "devices",
	"LogConfig":            "log_config",
}

var dockerLimitFields = map[string]string{
	"PidsLimit":         "pids_limit",
	"Memory":            "mem_limit",
	"MemoryReservation": "mem_reservation",
	"CpuShares":         "cpu_shares",
	"NanoCpus":          "nano_cpus",
	"CpuPeriod":         "cpu_period",
	"CpuQuota":          "cpu_quota",
	"ShmSize":           "shm_size",
}

// dockerCreateConfig translates inspect fields used in the released single-container review.
func dockerCreateConfig(inspect, host map[string]any, image, name string) (map[string]any, error) {
	cfg := obj(inspect["Config"])
	if cfg == nil || image == "" || name == "" {
		return nil, ErrResponse
	}
	out := map[string]any{"image": image, "name": name}
	for src, dst := range map[string]string{
		"User":       "user",
		"WorkingDir": "working_dir",
		"Hostname":   "hostname",
		"Domainname": "domainname",
		"StopSignal": "stop_signal",
	} {
		if v := text(cfg[src]); strings.TrimSpace(v) != "" {
			out[dst] = v
		}
	}
	for src, dst := range map[string]string{"Entrypoint": "entrypoint", "Cmd": "command"} {
		switch v := cfg[src].(type) {
		case string, []any:
			out[dst] = v
		}
	}
	if v, ok := cfg["Env"].([]any); ok {
		out["environment"] = v
	}
	if v := obj(cfg["Labels"]); v != nil {
		out["labels"] = v
	}
	if v := obj(cfg["Healthcheck"]); len(v) > 0 {
		out["healthcheck"] = v
	}
	for src, dst := range map[string]string{"Tty": "tty", "OpenStdin": "stdin_open"} {
		if b, ok := cfg[src].(bool); ok {
			out[dst] = b
		}
	}
	stdio := map[string]any{}
	for _, key := range []string{"AttachStdin", "AttachStdout", "AttachStderr", "StdinOnce"} {
		if b, ok := cfg[key].(bool); ok {
			stdio[key] = b
		}
	}
	if len(stdio) > 0 {
		out["_releasetracker_stdio"] = stdio
	}
	if n, ok := cfg["StopTimeout"].(json.Number); ok {
		if i, err := n.Int64(); err == nil && i >= 0 {
			out["stop_timeout"] = n
		}
	}
	for _, key := range []string{"ContainerIDFile", "LxcConf"} {
		if inspectNonempty(host[key]) {
			return nil, ErrResponse
		}
	}
	for src, dst := range dockerHostFields {
		if v := host[src]; inspectNonempty(v) || src == "MemorySwappiness" && v == json.Number("0") {
			out[dst] = v
		}
	}
	for src, dst := range dockerLimitFields {
		if n, ok := host[src].(json.Number); ok {
			if i, err := n.Int64(); err == nil && (i > 0 || i == -1 && (src == "PidsLimit" || src == "CpuQuota")) {
				out[dst] = n
			}
		}
	}
	if b, ok := host["Init"].(bool); ok {
		out["init"] = b
	}
	for src, dst := range map[string]string{"MaskedPaths": "masked_paths", "ReadonlyPaths": "readonly_paths"} {
		if v, ok := host[src].([]any); ok {
			out[dst] = v
		}
	}
	if v := obj(host["RestartPolicy"]); text(v["Name"]) != "" {
		out["restart_policy"] = v
	}
	for _, key := range []string{"Sysctls", "Sysctl"} {
		if v := obj(host[key]); len(v) > 0 {
			out["sysctls"] = v
			break
		}
	}
	bindings := obj(host["PortBindings"])
	var exposed []string
	for port := range obj(cfg["ExposedPorts"]) {
		if strings.TrimSpace(port) != "" && !inspectNonempty(bindings[port]) {
			exposed = append(exposed, port)
		}
	}
	if len(exposed) > 0 {
		slices.Sort(exposed)
		ports := make([]any, len(exposed))
		for i, p := range exposed {
			ports[i] = p
		}
		out["_releasetracker_exposed_ports"] = ports
	}
	ports := map[string]any{}
	for port, raw := range bindings {
		list, _ := raw.([]any)
		var pairs []any
		for _, r := range list {
			b := obj(r)
			var portNumber string
			switch v := b["HostPort"].(type) {
			case string:
				portNumber = v
			case json.Number:
				portNumber = v.String()
			}
			n, err := strconv.ParseInt(strings.TrimSpace(portNumber), 10, 64)
			if err != nil {
				continue
			}
			pairs = append(pairs, []any{text(b["HostIp"]), json.Number(strconv.FormatInt(n, 10))})
		}
		switch len(pairs) {
		case 0:
		case 1:
			ports[port] = pairs[0]
		default:
			ports[port] = pairs
		}
	}
	if len(ports) > 0 {
		out["ports"] = ports
	}
	if err := dockerMountConfig(out, host); err != nil {
		return nil, err
	}
	return out, nil
}

func inspectNonempty(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		return x != "0"
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return false
}

func dockerMountConfig(out, host map[string]any) error {
	binds, _ := host["Binds"].([]any)
	volumes := map[string]any{}
	targets := map[string]bool{}
	duplicate := false
	for _, v := range binds {
		p := strings.Split(text(v), ":")
		if len(p) < 2 {
			continue
		}
		mode := "rw"
		if len(p) >= 3 {
			mode = p[2]
		}
		if _, ok := volumes[p[0]]; ok {
			duplicate = true
		}
		volumes[p[0]] = map[string]any{"bind": p[1], "mode": mode}
		targets[strings.TrimSpace(p[1])] = true
	}
	if duplicate {
		out["volumes"] = binds
	} else if len(volumes) > 0 {
		out["volumes"] = volumes
	}
	raw, _ := host["Mounts"].([]any)
	var mounts []any
	for _, v := range raw {
		m := obj(v)
		target := text(m["Target"])
		if target == "" {
			target = text(m["Destination"])
		}
		target = strings.TrimSpace(target)
		if target == "" || targets[target] {
			continue
		}
		mt, ok := m["Type"].(string)
		if !ok {
			continue
		}
		mt = strings.ToLower(strings.TrimSpace(mt))
		switch mt {
		case "volume", "bind", "tmpfs", "npipe":
		default:
			return ErrResponse
		}
		source := text(m["Source"])
		if source == "" {
			source = text(m["Name"])
		}
		source = strings.TrimSpace(source)
		item := map[string]any{"Type": mt, "Target": target}
		if source != "" {
			item["Source"] = source
		} else if mt == "tmpfs" {
			item["Source"] = nil
		} else {
			continue
		}
		if b, ok := m["ReadOnly"].(bool); ok {
			item["ReadOnly"] = b
		} else if b, ok := m["RW"].(bool); ok {
			item["ReadOnly"] = !b
		}
		for _, key := range []string{"BindOptions", "VolumeOptions", "TmpfsOptions"} {
			if v := obj(m[key]); len(v) > 0 {
				item[key] = v
			}
		}
		mounts = append(mounts, item)
	}
	if len(mounts) > 0 {
		out["mounts"] = mounts
	}
	return nil
}
