package deployplan

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"maps"
	"strings"
)

var ErrKubeNeverPull = errors.New("kube_never_pull_blocked")
var ErrKubeImageRepository = errors.New("kube_image_repository_mismatch")
var ErrKubeManifest = errors.New("kube_manifest_unverified")

type ServiceAdmissionRead func(context.Context, deployenv.Material, Object, []byte, BoundServices) (Evidence, error)

// StackCheckpoint receives the private snapshot and a separately filtered readiness baseline.
type StackCheckpoint func(context.Context, Evidence, Object, Object) error

// ContainerCheckpoint returns the recorded Podman member whose ID and markers authorize replacement.
type ContainerCheckpoint func(context.Context, Evidence, Object, Object) (Object, error)
type ContainerApply func(context.Context, deployenv.Material, Object, []byte, BoundServices, map[string]string, ContainerCheckpoint, func(context.Context, string) error) error
type StackApply func(context.Context, deployenv.Material, Object, []byte, BoundServices, map[string]string, StackCheckpoint) error
type StackReplicaApply func(context.Context, deployenv.Material, Object, []byte, BoundServices, map[string]string, StackCheckpoint, func(context.Context, string) error) error
type ComposeReplicaApply func(context.Context, deployenv.Material, Object, []byte, BoundServices, map[string]string, StackCheckpoint, func(context.Context, string, string) error) error
type PodmanComposeApply func(context.Context, deployenv.Material, Object, []byte, BoundServices, map[string]string, ContainerCheckpoint, func(context.Context, string, string) error) error

// KubeRefreshSameTag uses only the bound service's admission proof. Pull policy governs permission separately.
func KubeRefreshSameTag(service, current, target string, proofs []Object) bool {
	if current != target || strings.Contains(target, "@") {
		return false
	}
	for _, proof := range proofs {
		if proof["service"] == service && proof["same_artifact"] == false {
			return true
		}
	}
	return false
}

// KubeAdmissionEvidence projects an adapter-verified snapshot and frozen targets. It neither verifies Pod artifacts nor authorizes a write.
func KubeAdmissionEvidence(m deployenv.Material, ref, snapshot Object, targets map[string]string, markers, proofs []Object, key []byte) (Evidence, error) {
	var zero Evidence
	if m.Kind != "kubernetes" || ref["mode"] != "kubernetes_workload" || len(targets) == 0 || recovery.ValidateKubeSnapshot(ref, snapshot) != "" {
		return zero, ErrEvidence
	}
	artifact, _ := snapshot["artifact_evidence"].(Object)
	if artifact["status"] == "unavailable" && artifact["reason"] != "legacy_scope" {
		return zero, ErrEvidence
	}
	workload := snapshot["workload"].(Object)
	meta, _ := workload["metadata"].(Object)
	uid, _ := meta["uid"].(string)
	if uid == "" {
		return zero, ErrEvidence
	}
	images := snapshot["containers"].(Object)
	observed := Object{"images": maps.Clone(images)}
	if snapshot["recovery_scope"] == "workload_spec" {
		spec, ok := workload["api_spec"].(Object)
		if !ok || len(spec) == 0 {
			return zero, ErrEvidence
		}
		observed = recovery.ProjectSpec(spec)
	}
	desired := recovery.NormalizeConfiguration(observed)
	containers := desired["images"]
	if spec, ok := desired["spec"].(Object); ok {
		template, _ := spec["template"].(Object)
		pod, _ := template["spec"].(Object)
		containers = pod["containers"]
	}
	members, ok := containers.(Object)
	if !ok {
		return zero, ErrEvidence
	}
	for service, image := range targets {
		current, ok := images[service].(string)
		if !ok || image == "" {
			return zero, ErrEvidence
		}
		refresh := KubeRefreshSameTag(service, current, image, proofs)
		if desired["spec"] == nil {
			if refresh {
				return zero, ErrEvidence
			}
			members[service] = image
			continue
		}
		container, ok := members[service].(Object)
		if !ok || container["image"] != current {
			return zero, ErrEvidence
		}
		if refresh && container["imagePullPolicy"] == "Never" && ref["allow_never_pull_override"] != true {
			return zero, ErrKubeNeverPull
		}
		container["image"] = image
		if refresh {
			container["imagePullPolicy"] = "Always"
		}
	}
	physical := maps.Clone(ref)
	delete(physical, "allow_never_pull_override")
	var credential any
	if m.CredentialID != nil {
		credential = *m.CredentialID
	}
	runtime, e := digest(Object{"type": m.Kind, "config": m.Config, "credential_id": credential})
	if e != nil {
		return zero, e
	}
	target, e := digest(Object{"mode": "kubernetes_workload", "target": physical})
	if e != nil {
		return zero, e
	}
	identity := Object{"uid": uid, "members": []any{}}
	for _, name := range strings.Fields("deployment_environment_type mode container_id container_name pod_id endpoint_id stack_id stack_name engine_identity") {
		identity[name] = snapshot[name]
	}
	artifacts := Object{"recovery": snapshot["recovery_evidence"], "preserved_host_config": snapshot["host_config"], "pod_relation": snapshot["pod_relation_payload"], "images": artifact["images"], "members": []any{}}
	state := Object{"configuration": observed, "identity": legacyjson.EnvironmentV1(identity, "members"), "artifacts": artifacts}
	stateHash, e := ProtectedState(key, state)
	if e != nil {
		return zero, e
	}
	configuration := Object{"mode": "kubernetes_workload", "target": physical, "current_services": maps.Clone(images), "runtime_configuration": stateHash}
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
	diff := recovery.ConfigurationDiff(observed, desired)
	ev := Evidence{Runtime: "kubernetes:" + runtime, Target: target, Configuration: configuration, Markers: markers, Recovery: "workload_images", VersionEvidence: proofs, ConfigurationHash: &currentHash, DesiredHash: &desiredHash, ConfigurationDiff: Object{"scope": diff.Scope, "lines": diff.Lines, "truncated": diff.Truncated}}
	if artifact["status"] == "verified" {
		artifacts["images"] = nil
		incomplete, e := ProtectedState(key, state)
		if e != nil {
			return zero, e
		}
		before := maps.Clone(configuration)
		before["runtime_configuration"] = incomplete
		baseline, e := digest(before)
		if e != nil {
			return zero, e
		}
		ev.PreRolloutHash = &baseline
	}
	return ev, nil
}
