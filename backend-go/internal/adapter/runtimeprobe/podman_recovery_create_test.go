package runtimeprobe

import (
	"encoding/json"
	"strings"
	"testing"
)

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
