package runtimeprobe

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
)

// Build a native create spec only for the pulled ID and the approved repository manifest.
func (e *Engine) podmanUpdateCreate(ctx context.Context, snap map[string]any, pin, pulledID string) (map[string]any, error) {
	repo, digest, ok := dockerUpdatePin(pin)
	if !ok || !pinnedDigest.MatchString(pulledID) || !strings.HasSuffix(e.target, "/libpod/version") || snap["deployment_environment_type"] != "podman" {
		return nil, ErrResponse
	}
	var image struct {
		deployplan.SSHImageRecord
		Config json.RawMessage
	}
	if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/images/"+url.PathEscape(pin)+"/json", &image); err != nil {
		return nil, err
	}
	if !image.HasRepositoryDigest(repo, digest) || strings.TrimPrefix(image.ID, "sha256:") != strings.TrimPrefix(pulledID, "sha256:") {
		return nil, ErrWorkloadChanged
	}
	defaults, err := decodeContainer(image.Config)
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if text(snap["pod_id"]) != "" {
		body, err = e.podmanComposeCreate(ctx, snap, snap, pulledID)
	} else {
		body, err = e.podmanReplacementBody(ctx, snap, snap, pulledID)
	}
	if err != nil {
		return nil, err
	}
	// Compare the native create options, not the old container's implicit image defaults.
	env, _ := obj(snap["create_config"])["environment"].([]any)
	ports := map[string]any{}
	for port, proto := range obj(body["expose"]) {
		ports[port+"/"+text(proto)] = map[string]any{}
	}
	for port := range obj(obj(snap["create_config"])["ports"]) {
		ports[port] = map[string]any{}
	}
	reviewed := map[string]any{
		"Env": env, "ExposedPorts": ports, "Labels": body["labels"], "Cmd": body["command"],
		"Entrypoint": body["entrypoint"], "WorkingDir": body["work_dir"], "User": body["user"],
		"Healthcheck": body["healthconfig"], "StopSignal": obj(snap["create_config"])["stop_signal"],
	}
	if err := applyImageDefaults(reviewed, defaults); err != nil {
		return nil, err
	}
	if vars, _ := reviewed["Env"].([]any); len(vars) > len(env) {
		merged := obj(body["env"])
		if merged == nil {
			merged = map[string]any{}
		}
		for _, raw := range vars[len(env):] {
			key, value, _ := strings.Cut(text(raw), "=")
			merged[key] = value
		}
		body["env"] = merged
	}
	return body, nil
}

// Pod-owned namespace settings are inherited by immutable pod ID, not copied as container dependencies.
func (e *Engine) podmanComposeCreate(ctx context.Context, current, snap map[string]any, id string) (map[string]any, error) {
	if current["container_name"] != snap["container_name"] || current["pod_id"] != snap["pod_id"] || !reflect.DeepEqual(current["pod_relation_payload"], snap["pod_relation_payload"]) {
		return nil, ErrWorkloadChanged
	}
	pod := text(snap["pod_id"])
	rel := obj(snap["pod_relation_payload"])
	if pod == "" && len(rel) == 0 {
		return e.podmanReplacementBody(ctx, current, snap, id)
	}
	if !nativeContainerID.MatchString(pod) || rel["pod_id"] != pod {
		return nil, ErrResponse
	}
	var p struct {
		Id, Name, InfraContainerID string
		CreateInfra                *bool
		CgroupPath                 string
		Containers                 []struct{ Id, Name string }
	}
	if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/pods/"+pod+"/json", &p); err != nil {
		return nil, err
	}
	if p.CreateInfra != nil && !*p.CreateInfra {
		if p.InfraContainerID != "" || rel["pod_create_infra"] != false || inspectNonempty(rel["pod_shared_namespaces"]) {
			return nil, ErrWorkloadChanged
		}
	} else if !nativeContainerID.MatchString(p.InfraContainerID) {
		return nil, ErrWorkloadChanged
	}
	if p.Id != pod || p.Name != snap["pod_name"] {
		return nil, ErrWorkloadChanged
	}
	found := false
	for _, c := range p.Containers {
		if c.Id == current["container_id"] && c.Name == snap["container_name"] {
			found = true
		}
	}
	if !found {
		return nil, ErrWorkloadChanged
	}
	source, err := e.inspectContainer(ctx, map[string]any{"mode": "container", "container_id": current["container_id"]})
	if err != nil {
		return nil, err
	}
	if source["Id"] != current["container_id"] || source["Pod"] != pod {
		return nil, ErrWorkloadChanged
	}
	relation, err := e.composePodRelation(ctx, source, engineComposeLabels(source, true))
	if err != nil {
		return nil, err
	}
	image, err := e.containerImage(ctx, source)
	if err != nil {
		return nil, err
	}
	live, err := engineMemberReview("podman", source, image, nil, relation)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(live, current) {
		return nil, ErrWorkloadChanged
	}
	cfg := maps.Clone(obj(snap["create_config"]))
	network := maps.Clone(obj(snap["network_config"]))
	if cfg == nil || network == nil {
		return nil, ErrResponse
	}
	// A parent provided by the pod is inherited, never applied as a custom cgroup.
	if parent := cfg["cgroup_parent"]; parent != nil {
		if p.CgroupPath == "" || parent != p.CgroupPath || obj(current["create_config"])["cgroup_parent"] != parent {
			return nil, ErrWorkloadChanged
		}
		delete(cfg, "cgroup_parent")
	}
	shared, _ := rel["pod_shared_namespaces"].([]any)
	for _, pair := range [][2]string{{"net", "network_mode"}, {"ipc", "ipc_mode"}, {"uts", "uts_mode"}, {"pid", "pid_mode"}} {
		if !slices.Contains(shared, any(pair[0])) {
			continue
		}
		if cfg[pair[1]] != obj(current["create_config"])[pair[1]] {
			return nil, ErrWorkloadChanged
		}
		target, ok := strings.CutPrefix(text(cfg[pair[1]]), "container:")
		if !ok || !nativeContainerID.MatchString(target) {
			return nil, ErrResponse
		}
		if pair[0] == "net" {
			if target != p.InfraContainerID || network["network_mode"] != cfg[pair[1]] || network["dropped_empty_network_count"] != nil {
				return nil, ErrWorkloadChanged
			}
			infra, err := e.inspectContainer(ctx, map[string]any{"mode": "container", "container_id": p.InfraContainerID})
			if err != nil {
				return nil, err
			}
			if infra["Id"] != p.InfraContainerID || infra["Pod"] != pod || !reflect.DeepEqual(obj(network["endpoints"]), obj(obj(infra["NetworkSettings"])["Networks"])) {
				return nil, ErrWorkloadChanged
			}
			delete(network, "endpoints")
			delete(network, "network_mode")
		}
		if pair[0] == "uts" {
			delete(cfg, "hostname")
		}
		if pair[0] == "ipc" {
			delete(cfg, "shm_size")
		}
		delete(cfg, pair[1])
	}
	input := maps.Clone(snap)
	input["create_config"], input["network_config"] = cfg, network
	body, err := e.podmanReplacementBody(ctx, current, input, id)
	if err != nil {
		return nil, err
	}
	// Libpod appends HOSTNAME for the shared UTS namespace; replaying it creates a duplicate.
	if env := obj(body["env"]); slices.Contains(shared, any("uts")) && env["HOSTNAME"] == obj(snap["create_config"])["hostname"] && text(env["HOSTNAME"]) != "" {
		delete(env, "HOSTNAME")
	}
	body["pod"] = pod
	return body, nil
}
