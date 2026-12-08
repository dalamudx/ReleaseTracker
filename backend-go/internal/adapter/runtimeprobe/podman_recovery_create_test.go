package runtimeprobe

import (
	"encoding/json"
	"strings"
	"testing"
)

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
