package runtimeprobe

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
)

// engineReviewSnapshot projects only inputs used in a single-container review, never a restore payload.
func engineReviewSnapshot(kind string, inspect map[string]any, image string, identity map[string]any) (map[string]any, error) {
	return engineMemberReview(kind, inspect, image, identity, nil)
}

func engineMemberReview(kind string, inspect map[string]any, image string, identity, relation map[string]any) (map[string]any, error) {
	host, err := captureHostConfig(inspect)
	if err != nil {
		return nil, err
	}
	id, name := text(inspect["Id"]), strings.TrimLeft(text(inspect["Name"]), "/")
	cfg, err := dockerCreateConfig(inspect, host, image, name)
	if err != nil {
		return nil, err
	}
	imageID := text(inspect["Image"])
	if imageID == "" {
		imageID = text(inspect["ImageID"])
	}
	imageID = strings.TrimPrefix(imageID, "sha256:")
	if !nativeContainerID.MatchString(imageID) {
		return nil, ErrResponse
	}
	network := map[string]any{}
	if mode := text(host["NetworkMode"]); mode != "" {
		network["network_mode"] = mode
	}
	if nets := obj(obj(inspect["NetworkSettings"])["Networks"]); len(nets) > 0 {
		endpoints := map[string]any{}
		dropped := 0
		for name, v := range nets {
			if obj(v) == nil {
				continue
			}
			if strings.TrimSpace(name) == "" {
				dropped++
				continue
			}
			endpoints[name] = v
		}
		network["endpoints"] = endpoints
		if dropped > 0 {
			network["dropped_empty_network_count"] = json.Number(strconv.Itoa(dropped))
		}
	}
	out := map[string]any{"deployment_environment_type": kind, "container_id": id, "container_name": name, "image": image, "create_config": cfg, "network_config": network, "recovery_evidence": map[string]any{"schema": json.Number("1"), "image_id": "sha256:" + imageID, "config_observed": true, "healthcheck": obj(inspect["Config"])["Healthcheck"]}}
	out["host_config"] = host
	out["pod_relation_payload"] = map[string]any{}
	switch kind {
	case "docker":
		out["engine_identity"] = identity
	case "podman":
		if relation == nil {
			if inspectNonempty(inspect["Pod"]) {
				return nil, ErrResponse
			}
			relation = podRelation(inspect)
		} else {
			out["pod_id"], out["pod_name"] = relation["pod_id"], relation["pod_name"]
		}
		out["pod_relation_payload"] = relation
		// Libpod v4 reports a signal number; v5 reports its Linux name.
		if sig := obj(inspect["Config"])["StopSignal"]; sig != nil && sig != "" {
			cfg["stop_signal"] = sig
		}
		if network["network_mode"] == "bridge" {
			network["bridge_policies"] = podmanBridgePolicies(obj(inspect["Config"]), obj(network["endpoints"]))
		}
		if err := podmanReviewConfig(cfg, host); err != nil {
			return nil, err
		}
	default:
		return nil, ErrResponse
	}
	return out, nil
}

func (e *Engine) reviewDockerContainer(ctx context.Context, ref, snapshot map[string]any) (recovery.Comparison, error) {
	live, err := e.dockerRecoveryBaseline(ctx, ref, snapshot)
	if err != nil {
		return recovery.Comparison{}, err
	}
	return recovery.CompareEngineContainer(live, snapshot)
}

func (e *Engine) dockerRecoveryBaseline(ctx context.Context, ref, snapshot map[string]any) (map[string]any, error) {
	inspect, err := e.inspectDockerRecovery(ctx, ref, snapshot)
	if err != nil {
		return nil, err
	}
	image, err := e.containerImage(ctx, inspect)
	if err != nil {
		return nil, err
	}
	return engineReviewSnapshot("docker", inspect, image, obj(snapshot["engine_identity"]))
}
