package runtimeprobe

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDockerRecoveryStaticAddresses(t *testing.T) {
	for _, tc := range []struct {
		key, declared, observed string
		ok                      bool
	}{
		{"IPv4Address", "192.0.2.10", "192.0.2.10", true},
		{"IPv6Address", "2001:db8::10", "2001:db8:0::10", true},
		{"IPv4Address", "192.0.2.10", "192.0.2.11", false},
		{"IPv4Address", "2001:db8::10", "2001:db8::10", false},
		{"IPv6Address", "::ffff:192.0.2.10", "::ffff:192.0.2.10", false},
		{"IPv4Address", "192.0.2.0/24", "192.0.2.10", false},
		{"IPv6Address", "2001:db8::10%eth0", "2001:db8::10%eth0", false},
		{"LinkLocalIPs", "169.254.0.1", "169.254.0.1", false},
	} {
		ep := map[string]any{"IPAMConfig": map[string]any{tc.key: tc.declared}, "IPAddress": tc.observed, "GlobalIPv6Address": tc.observed}
		ips, err := dockerStaticAddresses(ep)
		if (err == nil) != tc.ok || tc.ok && ips[tc.key] != tc.declared {
			t.Fatal(tc, err)
		}
	}
	ips, err := dockerStaticAddresses(map[string]any{"IPAddress": "192.0.2.10"})
	if len(ips) != 0 || err != nil {
		t.Fatal("dynamic address became a fixed assignment")
	}
}

func TestDockerRecoveryAddressOccupancy(t *testing.T) {
	var network dockerRecoveryNetwork
	id := strings.Repeat("a", 64)
	if err := json.Unmarshal([]byte(`{"Scope":"local","Driver":"bridge","IPAM":{"Driver":"default"},"Containers":{"`+id+`":{"IPv4Address":"192.0.2.10/24","IPv6Address":"2001:db8::10/64"}}}`), &network); err != nil {
		t.Fatal(err)
	}
	for key, addr := range map[string]string{"IPv4Address": "192.0.2.10", "IPv6Address": "2001:db8:0::10"} {
		ips := map[string]any{key: addr}
		if network.checkAvailable(ips, id) != nil || network.checkAvailable(ips, strings.Repeat("b", 64)) == nil {
			t.Fatal("wrong owner", key)
		}
	}
	network.Containers = nil
	if network.checkAvailable(map[string]any{"IPv4Address": "192.0.2.11"}, id) == nil {
		t.Fatal("unobserved network passed")
	}
}
