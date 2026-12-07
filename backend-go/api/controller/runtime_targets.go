package controller

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/gin-gonic/gin"
	"net/url"
)

type targetStore interface {
	TargetMaterial(context.Context, string, int64) (runtimeconn.Material, error)
}

// RegisterRuntimeTargets is live-only; inventory grants no permission to bind or deploy.
func RegisterRuntimeTargets(r gin.IRoutes, s targetStore, read func(context.Context, runtimeconn.Material, *string) ([]map[string]any, error)) {
	const key = "runtime_connection_id"
	r.GET("/api/executors/runtime-connections/:runtime_connection_id/targets", func(c *gin.Context) {
		token, ok := sessionToken(c, false)
		if !ok {
			return
		}
		var issues []gin.H
		id := int64(trackerInt(url.Values{key: {c.Param(key)}}, key, 0, &issues))
		for _, issue := range issues {
			issue["loc"] = []string{"path", key}
		}
		ns := lastQuery(c.Request.URL.Query(), "namespace")
		if ns != nil && *ns == "" {
			issues = append(issues, gin.H{"type": "string_too_short", "loc": []string{"query", "namespace"}, "msg": "String should have at least 1 character", "input": "", "ctx": gin.H{"min_length": 1}})
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		ctx := c.Request.Context()
		m, e := s.TargetMaterial(ctx, token, id)
		if e != nil {
			probeError(c, e)
			return
		}
		if ns != nil && m.Kind != "kubernetes" {
			c.JSON(400, gin.H{"detail": "Runtime discovery failed: namespace filter is only supported for Kubernetes runtimes"})
			return
		}
		before, e := m.Fingerprint()
		if e != nil {
			probeError(c, e)
			return
		}
		items, e := read(ctx, m, ns)
		if e != nil {
			detail := "Runtime discovery failed"
			switch e {
			case runtimeconn.ErrNoConfiguredNamespace, runtimeconn.ErrSelectNamespace, runtimeconn.ErrOutsideNamespace:
				detail += ": " + e.Error()
			}
			c.JSON(400, gin.H{"detail": detail})
			return
		}
		current, e := s.TargetMaterial(ctx, token, id)
		if e != nil {
			probeError(c, e)
			return
		}
		if !probeUnchanged(c, id, before, current) {
			return
		}
		c.JSON(200, gin.H{"items": items, "total": len(items)})
	})
}
