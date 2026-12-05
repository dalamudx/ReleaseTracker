package sshruntime

import "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"

// Keep pre-update file bytes only in the private snapshot. The caller must encrypt it before committing a remote change.
func (p ComposeProject) deploymentSnapshot(m runtimeconn.Material, owner runtimeconn.SSHProjectOwner, token string, in SourceInputs, plan LiteralImagePlan, summary map[string]any, current, markers map[string]string) (map[string]any, error) {
	before, ok := in.files[plan.file]
	planID, _ := summary["plan_id"].(string)
	if !ok || m.Kind != "ssh" || m.ID <= 0 || p.Project != owner.Project || !lockToken.MatchString(token) || !fileDigest.MatchString(planID) || len(current) == 0 {
		return nil, errRecoveryFiles
	}
	inputs := map[string]any{}
	for name, v := range in.files {
		if v == nil {
			inputs[name] = nil
		} else {
			inputs[name] = fileHash(*v)
		}
	}
	changes := []any{}
	if before == nil || *before != plan.staged {
		var old any
		if before != nil {
			old = *before
		}
		changes = append(changes, map[string]any{"path": plan.file, "before": old, "after_sha256": fileHash(plan.staged)})
	}
	identity := m.SSHSnapshotIdentity()
	if markers == nil {
		markers = map[string]string{}
	}
	return map[string]any{"target": p.model(), "connection_id": m.ID, "host_key": m.Config["host_key"], "connection_identity": identity, "lock_token": token, "lock_path": projectLockPath(owner.Directory, p.Project), "inputs": inputs, "changes": changes, "previous_images": current, "plan_id": planID, "managed_markers": markers}, nil
}
