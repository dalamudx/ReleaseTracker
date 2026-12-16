package recovery

import "testing"

func TestDockerComposeValidationRejectsMissingEvidence(t *testing.T) {
	ref := Object{"mode": "docker_compose", "project": "fixture"}
	entry := Object{"deployment_environment_type": "docker", "container_id": "saved", "container_name": "api-1", "image": "repo:old", "create_config": Object{"image": "repo:old", "name": "api-1"}}
	snap := Object{"mode": "docker_compose", "project": "wrong", "deployment_environment_type": "docker", "image": "api=repo:old", "snapshots": []any{entry}}
	if msg := ValidateDockerCompose(ref, snap); msg != "snapshot.project must match target_ref.project" {
		t.Fatal(msg)
	}
	snap["project"] = "fixture"
	if msg := ValidateDockerCompose(ref, snap); msg != "compose snapshot lacks verified container recovery evidence" {
		t.Fatal(msg)
	}
	entry["create_config"].(Object)["name"] = "other"
	if msg := ValidateDockerCompose(ref, snap); msg != "snapshot create name does not match captured container name" {
		t.Fatal(msg)
	}
}
