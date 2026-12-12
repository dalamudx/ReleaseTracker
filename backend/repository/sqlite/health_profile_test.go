package sqlite

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestNativeProfileScope(t *testing.T) {
	for _, tc := range []struct {
		mode, strategy string
		allowed        bool
	}{
		{"helm_release", "helm_status", true}, {"container", "helm_status", false}, {"kubernetes_workload", "helm_status", false}, {"ssh_compose", "runtime_native", false}, {"portainer_stack", "runtime_native", true}, {"docker_compose", "runtime_native", true}, {"kubernetes_workload", "runtime_native", true},
	} {
		t.Run(tc.mode+"-"+tc.strategy, func(t *testing.T) {
			profile := fields{"strategy": tc.strategy, "attempt_timeout_seconds": json.Number("2"), "interval_seconds": json.Number("1"), "probe_window_seconds": json.Number("4")}
			got, err := readinessOnlySnapshot(t.Context(), nil, profile, tc.mode, true)
			if tc.allowed {
				if err != nil || got["readiness_enabled"] != true || got["strategy"] != tc.strategy {
					t.Fatal(got, err)
				}
			} else if !errors.Is(err, errSnapshotUnsupported) {
				t.Fatal("invalid strategy allowed", got, err)
			}
			profile["probe_window_seconds"] = json.Number("1")
			if _, err := readinessOnlySnapshot(t.Context(), nil, profile, tc.mode, true); !errors.Is(err, errSnapshotUnsupported) {
				t.Fatal("invalid timing accepted", err)
			}
		})
	}
}
func TestManualTCPFrozenProfile(t *testing.T) {
	input := fields{"strategy": "manual_tcp", "tcp": fields{"host": " localhost ", "port": json.Number("1234")}, "attempt_timeout_seconds": json.Number("2"), "probe_window_seconds": json.Number("5"), "interval_seconds": json.Number("1")}
	snap, err := readinessOnlySnapshot(t.Context(), nil, input, "container", true)
	if err != nil || snap["readiness_enabled"] != true || snap["tcp"].(fields)["host"] != "localhost" {
		t.Fatal(snap, err)
	}
	if _, err := readinessOnlySnapshot(t.Context(), nil, input, "ssh_compose", true); !errors.Is(err, errSnapshotUnsupported) {
		t.Fatal("SSH Compose accepted a manual application probe")
	}
	for _, v := range []any{nil, fields{"host": "http://example.invalid", "port": 80}, fields{"host": "localhost", "port": 0}, fields{"host": "localhost", "port": 65536}, fields{"host": "localhost", "port": "23"}} {
		input["tcp"] = v
		if _, err = readinessOnlySnapshot(t.Context(), nil, input, "container", true); !errors.Is(err, errSnapshotUnsupported) {
			t.Fatal(v, err)
		}
	}
}

func TestManualHTTPFrozenProfile(t *testing.T) {
	input := fields{"strategy": "manual_http", "http": fields{"host": " svc.example ", "port": json.Number("8080"), "path": "/ready", "expected_status_codes": []any{json.Number("200")}, "headers": fields{"X-Probe": "isolated"}}, "attempt_timeout_seconds": json.Number("1"), "interval_seconds": json.Number("1"), "probe_window_seconds": json.Number("5")}
	snap, e := readinessOnlySnapshot(t.Context(), nil, input, "container", true)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(snap)
	if e != nil {
		t.Fatal(e)
	}
	s := string(raw)
	restored, e := materialJSON(&s)
	if e != nil {
		t.Fatal(e)
	}
	again, e := readinessOnlySnapshot(t.Context(), nil, restored, "container", true)
	if e != nil || !sameBindingJSON(snap, again) {
		t.Fatal("profile changed across reopening", e)
	}
	cfg := again["http"].(fields)
	if cfg["host"] != "svc.example" || cfg["method"] != "GET" || cfg["scheme"] != "http" {
		t.Fatal(cfg)
	}
	if _, err := readinessOnlySnapshot(t.Context(), nil, input, "ssh_compose", true); !errors.Is(err, errSnapshotUnsupported) {
		t.Fatal("SSH Compose accepted a manual application probe")
	}
	for _, v := range []fields{{"host": "test.invalid", "path": "/", "headers": fields{"Host": "other"}}, {"host": "test.invalid", "path": "/", "headers": fields{"X": nil}}, {"host": "test.invalid", "path": "/", "port": 9000}, {"host": "test.invalid", "path": "/", "expected_body_regex": "["}} {
		input["http"] = v
		if _, err := readinessOnlySnapshot(t.Context(), nil, input, "container", true); !errors.Is(err, errSnapshotUnsupported) {
			t.Fatal("invalid manual HTTP profile accepted")
		}
	}
}
