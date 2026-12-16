package deployplan

import (
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"maps"
	"reflect"
)

// StackAdmissionEvidence binds declarations and native observations. Only selected service images may change in the proposed document.
func StackAdmissionEvidence(m deployenv.Material, ref, observed, desired, live, overrides, inventory Object, targets map[string]string, markers, proofs []Object, key []byte) (Evidence, error) {
	var zero Evidence
	if m.Kind != "portainer" || ref["mode"] != "portainer_stack" || len(live) == 0 || len(targets) == 0 {
		return zero, ErrEvidence
	}
	expected := recovery.NormalizeConfiguration(observed)
	compose, _ := expected["compose"].(Object)
	services, _ := compose["services"].(Object)
	current := Object{}
	for name, row := range services {
		spec, _ := row.(Object)
		v, ok := spec["image"].(string)
		if !ok || v == "" || overrides[name] == nil {
			return zero, ErrEvidence
		}
		current[name] = v
	}
	for name, img := range targets {
		spec, ok := services[name].(Object)
		if !ok || img == "" {
			return zero, ErrEvidence
		}
		spec["image"] = img
	}
	if !reflect.DeepEqual(expected, desired) {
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
	target, e := digest(Object{"mode": "portainer_stack", "target": ref})
	if e != nil {
		return zero, e
	}
	identity := Object{"deployment_environment_type": "portainer", "mode": nil, "container_id": nil, "container_name": nil, "pod_id": nil, "stack_id": ref["stack_id"], "stack_name": ref["stack_name"], "endpoint_id": ref["endpoint_id"], "engine_identity": nil, "uid": nil, "members": []any{}}
	artifacts := Object{"recovery": inventory, "preserved_host_config": nil, "pod_relation": nil, "images": nil, "members": []any{}}
	state, e := ProtectedState(key, Object{"configuration": observed, "identity": legacyjson.EnvironmentV1(identity, "members"), "artifacts": artifacts, "native_configuration": live})
	if e != nil {
		return zero, e
	}
	hash := func(v Object) (string, error) {
		x := maps.Clone(v)
		x["native_configuration"] = overrides
		return ConfigurationHash(key, x)
	}
	a, e := hash(observed)
	if e != nil {
		return zero, e
	}
	b, e := hash(desired)
	if e != nil {
		return zero, e
	}
	diff := recovery.ConfigurationDiff(observed, desired)
	return Evidence{Runtime: "portainer:" + runtime, Target: target, Configuration: Object{"mode": "portainer_stack", "target": ref, "current_services": current, "runtime_configuration": state}, Markers: markers, Recovery: "stack_config", VersionEvidence: proofs, ConfigurationHash: &a, DesiredHash: &b, ConfigurationDiff: Object{"scope": "stack_configuration", "lines": diff.Lines, "truncated": diff.Truncated}}, nil
}
