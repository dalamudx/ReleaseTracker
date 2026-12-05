package controller

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/gin-gonic/gin"
)

type sshDiscoverer interface {
	DiscoverSSHProjects(context.Context, string, []byte, runtimeconn.SSHDiscoveryRead) (runtimeconn.ProjectDiscovery, error)
}

// RegisterSSHDiscovery is for the live administrator server, never the frozen preview.
func RegisterSSHDiscovery(r gin.IRoutes, s sshDiscoverer, probe runtimeconn.SSHDiscoveryRead) {
	r.POST("/api/executors/ssh/compose/discover", func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		raw, ok := probeBody(c)
		if !ok {
			return
		}
		v, e := s.DiscoverSSHProjects(c.Request.Context(), token, raw, probe)
		if e != nil {
			probeError(c, e)
			return
		}
		c.JSON(200, v)
	})
}
