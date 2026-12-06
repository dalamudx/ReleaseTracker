package recovery

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestReleasedEngineContainerProjection(t *testing.T) {
	path := os.Getenv("RT_ENGINE_PROJECTION")
	if path == "" {
		t.Skip("requires released engine projection oracle")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Snapshot, Expected Object }
	if err := json.Unmarshal(b, &cases); err != nil || len(cases) != 8 {
		t.Fatal("invalid released projection cases", err)
	}
	for i, c := range cases {
		before, _ := json.Marshal(c.Snapshot)
		got, err := ProjectEngineContainer(c.Snapshot)
		after, _ := json.Marshal(c.Snapshot)
		if err != nil || !reflect.DeepEqual(got, c.Expected) || string(before) != string(after) {
			t.Fatal("engine projection mismatch or mutated input", i, err)
		}
	}
}

func TestEngineProjectionRejectsMalformedEndpoint(t *testing.T) {
	for _, data := range []any{"bad", Object{"Aliases": "bad"}, Object{"Links": []any{1}}, Object{"IPAMConfig": true}} {
		if _, err := ProjectEngineContainer(Object{"create_config": Object{}, "network_config": Object{"endpoints": Object{"net": data}}}); err == nil {
			t.Fatal("malformed endpoint was accepted")
		}
	}
}
