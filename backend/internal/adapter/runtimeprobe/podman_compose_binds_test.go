package runtimeprobe

import (
	"maps"
	"testing"
)

func TestPodmanComposeBinds(t *testing.T) {
	m := map[string]any{"source": "/source", "destination": "/data", "type": "bind", "options": []any{"ro", "rprivate"}, "read_only": true, "propagation": "rprivate"}
	cfg := func(m map[string]any) map[string]any { return map[string]any{"mounts": []any{m}} }
	good := cfg(m)
	got, err := podmanComposeBinds(good, good)
	if err != nil || len(got) != 1 || len(obj(got[0])) != 4 {
		t.Fatal(got, err)
	}
	for _, kv := range []struct {
		k string
		v any
	}{{"read_only", false}, {"source", "relative"}, {"options", []any{"Z"}}, {"type", "volume"}, {"propagation", "shared"}} {
		bad := maps.Clone(m)
		bad[kv.k] = kv.v
		if b, e := podmanComposeBinds(cfg(bad), cfg(bad)); b != nil || e == nil {
			t.Fatal(kv.k)
		}
	}
	if b, e := podmanComposeBinds(good, nil); b != nil || e == nil {
		t.Fatal("accepted missing live mount")
	}
	good["volumes"] = map[string]any{"v": map[string]any{"bind": "/data"}}
	if b, e := podmanComposeBinds(good, good); b != nil || e == nil {
		t.Fatal("accepted conflicting destination")
	}
}
