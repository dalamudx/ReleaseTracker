package legacyjson

import (
	"reflect"
	"testing"
)

func TestEnvironmentSignatureKeys(t *testing.T) {
	type object = map[string]any
	config := object{"runtime_type": "user value", "deployment_environment_type": "another value"}
	executor := object{"deployment_environment_id": 4, "deployment_environment_type": "docker", "target_ref": config}
	want := object{"runtime_connection_id": 4, "runtime_type": "docker", "target_ref": config}
	if !reflect.DeepEqual(ExecutorV1(executor), want) || executor["deployment_environment_id"] != 4 {
		t.Fatal("executor signature changed or source mutated")
	}
	for _, key := range []string{"snapshots", "members"} {
		member := object{"deployment_environment_type": "podman", "create_config": config}
		source := object{"deployment_environment_type": "podman", key: []any{member}}
		old := object{"runtime_type": "podman", key: []any{object{"runtime_type": "podman", "create_config": config}}}
		if !reflect.DeepEqual(EnvironmentV1(source, key), old) || member["deployment_environment_type"] != "podman" {
			t.Fatal("group signature changed or member mutated", key)
		}
		if key == "snapshots" && (!UpgradeSnapshot(old) || !reflect.DeepEqual(old, source)) {
			t.Fatal("archived Compose snapshot did not round trip")
		}
	}
	if UpgradeSnapshot(object{"snapshots": []any{object{"runtime_type": "docker", "deployment_environment_type": "podman"}}}) {
		t.Fatal("ambiguous member accepted")
	}
}
