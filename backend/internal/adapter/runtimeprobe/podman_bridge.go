package runtimeprobe

import (
	"encoding/json"
	"reflect"
	"strings"
)

// Inspect does not distinguish assigned addresses from requested ones. Keep only
// the per-network policy, never CLI arguments or address values from the command.
func podmanBridgePolicies(config, endpoints recoveryObject) recoveryObject {
	args, _ := config["CreateCommand"].([]any)
	policies := recoveryObject{}
	for name := range endpoints {
		policies[name] = "observed"
	}
	if len(args) < 2 {
		return policies
	}
	if args[0] == "ReleaseTracker" {
		if len(args) == 2 && args[1] == "dynamic-bridge" && len(endpoints) == 1 {
			for name := range endpoints {
				policies[name] = "dynamic"
			}
		}
		var saved map[string]string
		if len(args) == 3 && args[1] == "bridge" && json.Unmarshal([]byte(text(args[2])), &saved) == nil {
			for name := range endpoints {
				switch policy := saved[name]; policy {
				case "dynamic", "ipv4", "ipv6", "ipv4+ipv6", "mac", "ipv4+mac", "ipv6+mac", "ipv4+ipv6+mac":
					policies[name] = policy
				}
			}
		}
		return policies
	}
	if args[0] != "podman" {
		return policies
	}
	// Options after the image belong to the application, not Podman.
	if cmd, _ := config["Cmd"].([]any); len(cmd) > 0 && len(cmd) < len(args) && reflect.DeepEqual(args[len(args)-len(cmd):], cmd) {
		args = args[:len(args)-len(cmd)]
	}
	created := false
	requested := map[string]string{}
	var global string
	for i := 1; i < len(args); i++ {
		arg, ok := args[i].(string)
		if !ok {
			return policies
		}
		key, value, inline := strings.Cut(arg, "=")
		switch key {
		case "run", "create":
			created = true
		case "--ip":
			global += "ipv4"
		case "--ip6":
			global += "ipv6"
		case "--mac-address":
			global += "mac"
		case "--network", "--net":
			if !inline {
				i++
				if i == len(args) {
					return policies
				}
				value = text(args[i])
			}
			name, opts, _ := strings.Cut(value, ":")
			if name == "bridge" && endpoints[name] == nil {
				name = "podman"
			}
			flags := requested[name]
			for option := range strings.SplitSeq(opts, ",") {
				k, _, _ := strings.Cut(option, "=")
				switch k {
				case "ip":
					flags += "ipv4"
				case "ip6":
					flags += "ipv6"
				case "mac":
					flags += "mac"
				}
			}
			requested[name] = flags
		}
	}
	if !created || global != "" && len(endpoints) != 1 {
		return policies
	}
	for name := range endpoints {
		flags, explicit := requested[name]
		if !explicit && (len(requested) != 0 || name != "podman" && global == "") {
			continue
		}
		var fields []string
		for _, flag := range []string{"ipv4", "ipv6", "mac"} {
			if strings.Contains(flags+global, flag) {
				fields = append(fields, flag)
			}
		}
		if len(fields) == 0 {
			policies[name] = "dynamic"
		} else {
			policies[name] = strings.Join(fields, "+")
		}
	}
	return policies
}

func podmanBridgeID(snap recoveryObject, name string) string {
	net := obj(snap["network_config"])
	ep := obj(obj(net["endpoints"])[name])
	id := text(ep["NetworkID"])
	if net["network_mode"] != "bridge" || net["dropped_empty_network_count"] != nil || name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
		return ""
	}
	if !nativeContainerID.MatchString(id) || ep["IPAMConfig"] != nil || ep["DriverOpts"] != nil || ep["Links"] != nil {
		return ""
	}
	return id
}
