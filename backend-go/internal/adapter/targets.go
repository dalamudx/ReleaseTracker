// Package adapter composes runtime readers used by the live administrator API.
package adapter

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/helmrelease"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
)

func DiscoverTargets(ctx context.Context, m runtimeconn.Material, ns *string) ([]map[string]any, error) {
	switch m.Kind {
	case "docker", "podman":
		if ns != nil {
			return nil, runtimeconn.ErrMaterial
		}
		e, err := runtimeprobe.NewEngine(m)
		if err != nil {
			return nil, err
		}
		defer e.Close()
		return e.ContainerTargets(ctx, m.Kind)
	case "portainer":
		if ns != nil {
			return nil, runtimeconn.ErrMaterial
		}
		p, e := runtimeprobe.NewPortainer(m)
		if e != nil {
			return nil, e
		}
		defer p.Close()
		return p.StackTargets(ctx)
	case "kubernetes":
		k, e := runtimeprobe.NewKubernetes(m)
		if e != nil {
			return nil, e
		}
		defer k.Close()
		return k.WorkloadTargets(ctx, ns, func(ctx context.Context, ns, name string) map[string]string {
			return helmrelease.DiscoveryMetadata(ctx, m, ns, name)
		})
	}
	return nil, runtimeconn.ErrMaterial
}
