package recovery

import "testing"

func TestDockerSnapshotTargetValidation(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		set        func(Object, Object)
	}{
		{"normalized name", "", func(ref, snap Object) { ref["container_name"] = "/fixture" }},
		{"wrong runtime", "snapshot deployment_environment_type does not match recovery runtime", func(ref, snap Object) { snap["deployment_environment_type"] = "podman" }},
		{"wrong target", "snapshot container name does not match recovery target", func(ref, snap Object) { ref["container_name"] = "other" }},
		{"rename in create config", "snapshot create name does not match captured container name", func(ref, snap Object) { snap["create_config"].(Object)["name"] = "other" }},
		{"image differs", "snapshot.create_config.image must match snapshot.image", func(ref, snap Object) { snap["create_config"].(Object)["image"] = "nginx:2" }},
		{"no create config", "snapshot.create_config must be a non-empty dict", func(ref, snap Object) { delete(snap, "create_config") }},
		{"no captured identity", "snapshot must include container_id or container_name", func(ref, snap Object) { delete(snap, "container_id"); delete(snap, "container_name") }},
		{"new id needs inspect", "inspect", func(ref, snap Object) { ref["container_id"] = "new" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := Object{"mode": "container", "container_name": "fixture"}
			snap := Object{"deployment_environment_type": "docker", "container_name": "fixture", "container_id": "old", "image": "nginx:1", "create_config": Object{"name": "fixture", "image": "nginx:1"}}
			tc.set(ref, snap)
			msg, err := EngineSnapshotValidation("docker", ref, snap)
			if tc.want == "inspect" && err == ErrReview {
				return
			}
			if err != nil || msg != tc.want {
				t.Fatal(msg, err)
			}
		})
	}
}

func TestPodmanSnapshotQuotesIdentifiers(t *testing.T) {
	ref := Object{"mode": "container", "container_name": "fixture"}
	snap := Object{
		"deployment_environment_type": "podman", "container_name": "fixture", "image": "nginx:1",
		"container_id": "app'\"1", "pod_id": "pod\n2", "create_config": Object{"image": "nginx:1"},
	}
	msg, err := EngineSnapshotValidation("podman", ref, snap)
	if err != nil || msg != `Podman container "app'\"1" is a member of pod "pod\n2" and cannot be recreated independently` {
		t.Fatalf("unexpected validation result: %q, %v", msg, err)
	}
}
