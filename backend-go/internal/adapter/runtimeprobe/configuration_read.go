package runtimeprobe

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// ConfigurationImages returns display references only, never immutable deployment evidence.
func ConfigurationImages(ctx context.Context, m runtimeconn.Material, ref map[string]any) (map[string]any, error) {
	images := map[string]any{}
	var values map[string]string
	var err error
	switch m.Kind {
	case "docker", "podman":
		client, e := NewEngine(m)
		if e != nil {
			return nil, e
		}
		defer client.Close()
		if ref["mode"] == "docker_compose" {
			values, err = client.ComposeImages(ctx, ref)
		} else {
			image, e := client.ContainerImage(ctx, ref)
			err = e
			images["container"] = image
		}
	case "kubernetes":
		if ref["mode"] == "helm_release" {
			return images, nil
		}
		if ref["mode"] != "kubernetes_workload" {
			return nil, ErrResponse
		}
		client, e := NewKubernetes(m)
		if e != nil {
			return nil, e
		}
		defer client.Close()
		values, err = client.WorkloadImages(ctx, WorkloadRef{Namespace: text(ref["namespace"]), Kind: text(ref["kind"]), Name: text(ref["name"])})
	case "portainer":
		if ref["mode"] != "portainer_stack" {
			return nil, ErrResponse
		}
		client, e := NewPortainer(m)
		if e != nil {
			return nil, e
		}
		defer client.Close()
		result, e := client.StackImages(ctx, StackRef{Endpoint: portainerID(ref["endpoint_id"]), ID: portainerID(ref["stack_id"]), Name: text(ref["stack_name"])})
		err = e
		for key, image := range result {
			if image == nil {
				images[key] = nil
			} else {
				images[key] = *image
			}
		}
	default:
		return images, nil
	}
	if err != nil {
		return nil, err
	}
	for key, image := range values {
		images[key] = image
	}
	return images, nil
}
