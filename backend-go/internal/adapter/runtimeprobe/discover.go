package runtimeprobe

import (
	"context"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// Discover runs a form preview. It owns this short-lived client, never an executor's pooled client.
func Discover(ctx context.Context, m domain.Material) (any, error) {
	switch m.Kind {
	case "kubernetes":
		c, e := NewKubernetes(m)
		if e != nil {
			return nil, e
		}
		defer c.Close()
		return c.Namespaces(ctx)
	case "portainer":
		c, e := NewPortainer(m)
		if e != nil {
			return nil, e
		}
		defer c.Close()
		return c.Endpoints(ctx)
	default:
		return nil, domain.ErrMaterial
	}
}
