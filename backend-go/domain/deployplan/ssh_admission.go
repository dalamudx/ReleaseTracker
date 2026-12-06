package deployplan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// SSHFilePlanID uses the release's spaced JSON serialization, not the admission fingerprint's compact JSON.
func SSHFilePlanID(target, inputs Object, services, files []any) (string, error) {
	raw, e := legacyjson.Sorted(Object{"target": target, "inputs": inputs, "tool": target["tool"], "write_strategy": target["write_strategy"], "services": services, "files": files}, false)
	if e != nil {
		return "", e
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}

type SSHAdmissionRead func(context.Context, runtimeconn.Material, *runtimeconn.Material, Object, runtimeconn.SSHProjectOwner, []byte, BoundServices) (Evidence, error)

// SSHAdmissionEvidence derives the release's configured runtime and target IDs. Never bind the approval to an exposed credential or to the mutable target tag.
func SSHAdmissionEvidence(m runtimeconn.Material, ref, model Object, current map[string]string, h runtimeconn.SSHSourceEvidence, markers, proofs []Object) (Evidence, error) {
	var zero Evidence
	if m.Kind != "ssh" || len(current) == 0 || h.State == "" || h.Desired == "" || ref["mode"] != "ssh_compose" {
		return zero, ErrEvidence
	}
	var credential any
	if m.CredentialID != nil {
		credential = *m.CredentialID
	}
	runtime, e := digest(Object{"type": m.Kind, "config": m.Config, "credential_id": credential})
	if e != nil {
		return zero, e
	}
	target, e := digest(Object{"mode": "ssh_compose", "target": ref})
	if e != nil {
		return zero, e
	}
	services := Object{}
	for name, image := range current {
		services[name] = image
	}
	return Evidence{Runtime: "ssh:" + runtime, Target: target, Configuration: Object{"mode": "ssh_compose", "target": model, "current_services": services, "runtime_configuration": h.State}, Markers: markers, VersionEvidence: proofs, ConfigurationHash: &h.Current, DesiredHash: &h.Desired, Recovery: "ssh_files"}, nil
}
