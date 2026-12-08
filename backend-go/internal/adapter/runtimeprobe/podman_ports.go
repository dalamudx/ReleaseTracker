package runtimeprobe

import (
	"encoding/json"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Use the observed host port from capture, never a new ephemeral allocation.
func podmanPublishedPorts(raw any) ([]any, error) {
	ports := obj(raw)
	if len(ports) == 0 {
		return nil, ErrResponse
	}
	var out []any
	for _, key := range slices.Sorted(maps.Keys(ports)) {
		port, proto, ok := strings.Cut(key, "/")
		container, err := strconv.ParseUint(port, 10, 16)
		if !ok || err != nil || container == 0 || (proto != "tcp" && proto != "udp" && proto != "sctp") {
			return nil, ErrResponse
		}
		entries, ok := ports[key].([]any)
		if !ok || len(entries) == 0 {
			return nil, ErrResponse
		}
		if _, flat := entries[0].(string); flat {
			entries = []any{entries}
		}
		for _, r := range entries {
			pair, ok := r.([]any)
			if !ok || len(pair) != 2 {
				return nil, ErrResponse
			}
			ip, ok := pair[0].(string)
			if !ok {
				return nil, ErrResponse
			}
			p, ok := pair[1].(json.Number)
			n, err := p.Int64()
			if !ok || err != nil || n <= 0 || n > 65535 {
				return nil, ErrResponse
			}
			m := map[string]any{"container_port": container, "protocol": proto, "host_port": n}
			if ip != "" {
				if addr, err := netip.ParseAddr(ip); err != nil || addr.Zone() != "" {
					return nil, ErrResponse
				}
				m["host_ip"] = ip
			}
			out = append(out, m)
		}
	}
	return out, nil
}
