package deployplan

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"regexp"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
)

var helmEmbeddedSecret = regexp.MustCompile(`(?i)([a-z]+://[^/\s]*:[^/\s]*@|-----BEGIN .*PRIVATE KEY|Bearer\s+)`)

// HelmAdmissionEvidence projects a verified native release; it does not establish receipt identity or authorize a Helm operation.
func HelmAdmissionEvidence(m deployenv.Material, ref, snapshot, selected Object, currentDigest *string, markers []Object, key []byte) (Evidence, error) {
	var zero Evidence
	if m.Kind != "kubernetes" || ref["mode"] != "helm_release" || snapshot["mode"] != "helm_release" || snapshot["namespace"] != ref["namespace"] || snapshot["release_name"] != ref["release_name"] {
		return zero, ErrEvidence
	}
	for _, name := range []string{"namespace", "release_name", "chart_name"} {
		v, ok := ref[name].(string)
		if !ok || v == "" || snapshot[name] != v {
			return zero, ErrEvidence
		}
	}
	observed, e := HelmConfiguration(snapshot)
	if e != nil {
		return zero, e
	}
	var current any
	if currentDigest != nil {
		if chartDigest(*currentDigest) != *currentDigest {
			return zero, ErrEvidence
		}
		current = *currentDigest
	}
	observed["chart_digest"] = current
	desired := maps.Clone(observed)
	if v, ok := selected["chart_version"].(string); ok && v != "" {
		desired["chart_version"] = v
	}
	if v, ok := selected["chart_digest"].(string); ok && v != "" {
		d := chartDigest(v)
		if d == "" {
			return zero, ErrEvidence
		}
		desired["chart_digest"] = d
	}
	physical := maps.Clone(ref)
	for _, k := range strings.Fields("chart_version chart_digest chart_revision app_version allow_never_pull_override") {
		delete(physical, k)
	}
	var credential any
	if m.CredentialID != nil {
		credential = *m.CredentialID
	}
	runtime, e := digest(Object{"type": m.Kind, "config": m.Config, "credential_id": credential})
	if e != nil {
		return zero, e
	}
	target, e := digest(Object{"mode": "helm_release", "target": physical})
	if e != nil {
		return zero, e
	}
	identity := Object{"uid": nil, "members": []any{}}
	for _, name := range strings.Fields("deployment_environment_type mode container_id container_name pod_id endpoint_id stack_id stack_name engine_identity") {
		identity[name] = snapshot[name]
	}
	artifacts := Object{"recovery": snapshot["recovery_evidence"], "preserved_host_config": snapshot["host_config"], "pod_relation": snapshot["pod_relation_payload"], "images": nil, "members": []any{}}
	stateHash, e := ProtectedState(key, Object{"configuration": observed, "identity": legacyjson.EnvironmentV1(identity, "members"), "artifacts": artifacts})
	if e != nil {
		return zero, e
	}
	withNative := func(v Object) Object {
		v = maps.Clone(v)
		v["native_configuration"] = Object{}
		return v
	}
	currentHash, e := ConfigurationHash(key, withNative(observed))
	if e != nil {
		return zero, e
	}
	desiredHash, e := ConfigurationHash(key, withNative(desired))
	if e != nil {
		return zero, e
	}
	lines := []any{}
	truncated := false
	for _, field := range []string{"chart_digest", "chart_version"} {
		if reflect.DeepEqual(observed[field], desired[field]) {
			continue
		}
		for i, value := range []any{observed[field], desired[field]} {
			text, _ := value.(string)
			masked := helmEmbeddedSecret.MatchString(text)
			public := "[REDACTED]"
			if !masked {
				public, e = helmPublicJSON(value)
				if e != nil {
					return zero, e
				}
			}
			chars := []rune(public)
			if len(chars) > 4096 {
				public, truncated = string(chars[:4096])+"…", true
			}
			lines = append(lines, Object{"operation": []string{"-", "+"}[i], "path": "/" + field, "value": public, "redacted": masked})
		}
	}
	configuration := Object{"mode": "helm_release", "target": physical, "current_chart_version": observed["chart_version"], "current_chart_digest": current, "runtime_configuration": stateHash}
	return Evidence{Runtime: "kubernetes:" + runtime, Target: target, Configuration: configuration, Markers: markers, Recovery: "helm_revision", VersionEvidence: []Object{}, ConfigurationHash: &currentHash, DesiredHash: &desiredHash, ConfigurationDiff: Object{"scope": "helm_values_and_declared_manifest", "lines": lines, "truncated": truncated}}, nil
}

func helmPublicJSON(value any) (string, error) {
	s, e := legacyjson.Sorted(value, false)
	if e != nil {
		return "", ErrEvidence
	}
	var b bytes.Buffer
	if json.Compact(&b, []byte(s)) != nil {
		return "", ErrEvidence
	}
	return b.String(), nil
}
