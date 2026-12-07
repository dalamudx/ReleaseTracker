package sqlite

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestManualTCPFrozenProfile(t *testing.T) {
	input := fields{"strategy": "manual_tcp", "tcp": fields{"host": " localhost ", "port": json.Number("1234")}, "attempt_timeout_seconds": json.Number("2"), "probe_window_seconds": json.Number("5"), "interval_seconds": json.Number("1")}
	snap, err := readinessOnlySnapshot(t.Context(), nil, input, true)
	if err != nil || snap["readiness_enabled"] != true || snap["tcp"].(fields)["host"] != "localhost" {
		t.Fatal(snap, err)
	}
	for _, v := range []any{nil, fields{"host": "http://example.invalid", "port": 80}, fields{"host": "localhost", "port": 0}, fields{"host": "localhost", "port": 65536}, fields{"host": "localhost", "port": "23"}} {
		input["tcp"] = v
		if _, err = readinessOnlySnapshot(t.Context(), nil, input, true); !errors.Is(err, errSnapshotUnsupported) {
			t.Fatal(v, err)
		}
	}
}
