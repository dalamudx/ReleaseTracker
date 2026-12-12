package runtimeprobe

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPodmanNamedVolumes(t *testing.T) {
	spec := func(name, dest string, opts []any) map[string]any {
		return map[string]any{name: map[string]any{"bind": dest, "extended_mode": opts}}
	}
	got, e := podmanNamedVolumes(spec("fixture", "/data", []any{"ro", "nodev"}))
	if e != nil || len(got) != 1 || obj(got[0])["Name"] != "fixture" || obj(got[0])["Dest"] != "/data" {
		t.Fatal(got, e)
	}
	for _, v := range []any{spec("/host", "/data", []any{"ro"}), spec("fixture", "relative", []any{"rw"}), spec("fixture", "/data", []any{"U"}), spec("fixture", "/data", nil)} {
		if got, e := podmanNamedVolumes(v); e == nil || got != nil {
			t.Fatal("accepted lossy volume", v)
		}
	}
}
func TestPodmanRecoveryCPU(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		key, value string
		valid      bool
	}{
		{"period", "100000", true}, {"period", "999", false}, {"period", "1000001", false},
		{"quota", "45000", true}, {"quota", "-1", true}, {"quota", "500", false}, {"quota", "2.5", false},
		{"shares", "512", true}, {"shares", "1", false}, {"shares", "262145", false},
	} {
		v := json.Number(tc.value)
		body, err := podmanRecoveryBody(map[string]any{"create_config": map[string]any{"name": "fixture", "cpu_" + tc.key: v}}, id, "v2")
		if (err == nil) != tc.valid || tc.valid && obj(obj(body["resource_limits"])["cpu"])[tc.key] != v {
			t.Fatal(tc, err)
		}
	}
}
func TestPodmanRecoveryNanoCPU(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	for _, c := range []struct {
		nanos string
		quota int64
	}{{"450005000", 45000}, {"450015000", 45002}, {"1000", 0}} {
		body, err := podmanRecoveryBody(map[string]any{"create_config": map[string]any{"name": "fixture", "nano_cpus": json.Number(c.nanos)}}, id, "v2")
		if (err != nil) != (c.quota == 0) || err == nil && obj(obj(body["resource_limits"])["cpu"])["quota"] != c.quota {
			t.Fatal(c, err)
		}
	}
}
func TestPodmanRecoveryMemory(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	for _, group := range []string{"v1", "v2"} {
		cfg := map[string]any{"name": "fixture", "mem_limit": json.Number("83886080"), "mem_swappiness": json.Number("-1")}
		body, err := podmanRecoveryBody(map[string]any{"create_config": cfg}, id, group)
		memory := obj(obj(body["resource_limits"])["memory"])
		if err != nil || len(memory) != 1 || memory["limit"] != cfg["mem_limit"] {
			t.Fatal("unset swappiness must not override memory policy", group, err)
		}
	}
	for _, tc := range []struct {
		key   string
		value any
		valid bool
	}{
		{"mem_limit", json.Number("9007199254740993"), true}, {"memswap_limit", json.Number("-1"), true},
		{"mem_reservation", json.Number("-1"), false}, {"mem_limit", json.Number("1.5"), false},
		{"mem_limit", "100", false}, {"mem_swappiness", json.Number("101"), false},
	} {
		body, err := podmanRecoveryBody(map[string]any{"create_config": map[string]any{"name": "fixture", tc.key: tc.value}}, id, "v1")
		if (err == nil) != tc.valid {
			t.Fatal(tc.key, err)
		}
		if tc.valid {
			key := map[string]string{"mem_limit": "limit", "memswap_limit": "swap"}[tc.key]
			if obj(obj(body["resource_limits"])["memory"])[key] != tc.value {
				t.Fatal("changed memory setting", tc.key)
			}
		}
	}
}
func TestPodmanNoEntrypoint(t *testing.T) {
	body, err := podmanRecoveryBody(map[string]any{"create_config": map[string]any{"name": "fixture", "entrypoint": ""}}, "sha256:"+strings.Repeat("a", 64), "v2")
	argv, ok := body["entrypoint"].([]any)
	if err != nil || !ok || argv == nil || len(argv) != 0 {
		t.Fatal("empty entrypoint is not an empty argv", err)
	}
}
func TestPodmanRecoveryBodyRejectsLossyCreate(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	for _, c := range []struct {
		key   string
		value any
	}{{"auto_remove", true}, {"mounts", []any{}}, {"mem_swappiness", json.Number("1")}, {"environment", []any{"inherited"}}, {"environment", []any{"A=one", "A=two"}}, {"entrypoint", []any{"one", false}}, {"network_mode", "container:other"}, {"log_config", map[string]any{"Type": "journald", "Config": map[string]any{"tag": "fixture"}}}} {
		t.Run(c.key, func(t *testing.T) {
			body, err := podmanRecoveryBody(map[string]any{"create_config": map[string]any{"name": "fixture", c.key: c.value}}, id, "v2")
			if err == nil || body != nil {
				t.Fatal("lossy recreation accepted")
			}
		})
	}
}

func TestPodmanUpdatePreflightCgroupV2AllowsUnconfiguredMemorySwappiness(t *testing.T) {
	body, err := podmanRecoveryBody(map[string]any{
		"create_config": map[string]any{"name": "fixture", "mem_limit": json.Number("83886080"), "mem_swappiness": json.Number("0")},
	}, "sha256:"+strings.Repeat("a", 64), "v2")
	if err != nil {
		t.Fatal(err)
	}
	memory := obj(obj(body["resource_limits"])["memory"])
	if len(memory) != 1 || memory["limit"] != json.Number("83886080") || memory["swappiness"] != nil {
		t.Fatalf("unexpected cgroup-v2 memory config: %#v", memory)
	}
}
