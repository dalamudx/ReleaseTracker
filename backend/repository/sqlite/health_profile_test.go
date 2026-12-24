package sqlite

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestRetireAutoHealthStrategy(t *testing.T) {
	q, _, _ := runExecutorFixture(t)
	up, _ := parseDbmateSections(t, "../../dbmate/migrations/20261026000001_retire_auto_health_strategy.sql")
	seedEndpointObservation(t, q, fields{"health_check": fields{"strategy": "auto", "readiness_enabled": false}}, fields{"kind": "container"}, "nginx:2")
	execQueue(t, q, `UPDATE tasks SET payload=json_set(payload,'$.health_check',json('{"strategy":"auto","notify_result":true}')) WHERE id=100`)
	execQueue(t, q, `UPDATE executors SET health_check='{"strategy":"auto","failure_policy":"mark_degraded","readiness_timeout_seconds":90,"notify_result":true}' WHERE id=1`)
	execQueue(t, q, up)
	eqQuery(t, q, "none:true:false:mark_degraded:90:1", `SELECT json_extract(health_check,'$.strategy')||':'||json_type(health_check,'$.readiness_enabled')||':'||json_type(health_check,'$.use_default_strategy')||':'||json_extract(health_check,'$.failure_policy')||':'||json_extract(health_check,'$.readiness_timeout_seconds')||':'||json_extract(health_check,'$.notify_result') FROM executors WHERE id=1`)
	eqQuery(t, q, "none:true:1", `SELECT json_extract(payload,'$.health_check.strategy')||':'||json_type(payload,'$.health_check.readiness_enabled')||':'||json_extract(payload,'$.health_check.notify_result') FROM tasks WHERE id=100`)
	eqQuery(t, q, "none:false", `SELECT json_extract(executor_config,'$.health_check.strategy')||':'||json_type(executor_config,'$.health_check.readiness_enabled') FROM deployment_observations WHERE task_id=100`)
	execQueue(t, q, `UPDATE executors SET health_check='{"strategy":"none","use_default_strategy":true}' WHERE id=1`)
	execQueue(t, q, up)
	eqQuery(t, q, "true:false", `SELECT json_type(health_check,'$.readiness_enabled')||':'||json_type(health_check,'$.use_default_strategy') FROM executors WHERE id=1`)
	const frozen = `{"executor_id": 1, "health_check": {"readiness_enabled": true, "strategy": "auto", "use_default_strategy": false}}`
	execQueue(t, q, `UPDATE tasks SET payload=? WHERE id=100`, frozen)
	execQueue(t, q, up)
	eqQuery(t, q, `{"executor_id": 1, "health_check": {"readiness_enabled": true, "strategy": "none", "use_default_strategy": false}}`, `SELECT payload FROM tasks WHERE id=100`)
	execQueue(t, q, `UPDATE tasks SET state='failed',payload=? WHERE id=100`, frozen)
	const tcp = `{"strategy":"manual_tcp","tcp":{"host":"localhost","port":8080}}`
	execQueue(t, q, `UPDATE executors SET health_check=? WHERE id=1`, tcp)
	execQueue(t, q, up)
	eqQuery(t, q, tcp, `SELECT health_check FROM executors WHERE id=1`)
	eqQuery(t, q, frozen, `SELECT payload FROM tasks WHERE id=100`)
}
func TestGlobalReadinessStabilityValidation(t *testing.T) {
	q, _ := newTestQueue(t)
	const stable = "system.readiness_stable_seconds"
	const timeout = "system.readiness_timeout_seconds"
	if _, err := q.SaveSetting(t.Context(), stable, "20"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.SaveSetting(t.Context(), timeout, "20"); err == nil {
		t.Fatal("accepted a deadline equal to stability")
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM settings WHERE key=? AND value='20'`, timeout)
	if _, err := q.SaveSetting(t.Context(), timeout, "21"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.SaveSetting(t.Context(), stable, "22"); err == nil {
		t.Fatal("accepted stability longer than the deadline")
	}
	eqQuery(t, q, "20", `SELECT value FROM settings WHERE key=?`, stable)
}
func TestUnifiedReadinessProfile(t *testing.T) {
	profile := fields{"strategy": "manual_tcp", "tcp": fields{"host": "localhost", "port": json.Number("80")}, "readiness_timeout_seconds": json.Number("10"), "readiness_stable_seconds": json.Number("10"), "use_system_readiness_defaults": false}
	if _, err := readinessOnlySnapshot(t.Context(), nil, profile, "container", true); err == nil {
		t.Fatal("impossible stability period accepted")
	}
	profile["readiness_stable_seconds"] = json.Number("9")
	if _, err := readinessOnlySnapshot(t.Context(), nil, profile, "container", true); err != nil {
		t.Fatal(err)
	}
}
func TestNativeProfileScope(t *testing.T) {
	for _, tc := range []struct {
		mode, strategy string
		allowed        bool
	}{
		{"helm_release", "auto", false}, {"container", "auto", false}, {"docker_compose", "auto", false}, {"kubernetes_workload", "auto", false},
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
