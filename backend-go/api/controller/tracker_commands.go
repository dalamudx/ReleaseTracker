package controller

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/trackermgmt"
	"github.com/gin-gonic/gin"
)

// RegisterTrackerWrites is explicit: the frozen preview must never open a writer or mount these routes.
func RegisterTrackerWrites(r gin.IRoutes, a uc.Admin) {
	r.POST("/api/trackers/:tracker_name/check", func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		out, e := a.Check(c.Request.Context(), token, c.Param("tracker_name"))
		switch {
		case e == nil:
			c.JSON(202, out)
		case errors.Is(e, uc.ErrMissing), errors.Is(e, uc.ErrDisabled), errors.Is(e, uc.ErrSources):
			c.JSON(400, gin.H{"detail": e.Error()})
		case errors.Is(e, identity.ErrForbidden):
			c.JSON(403, gin.H{"detail": e.Error()})
		case errors.Is(e, identity.ErrUnavailable):
			c.JSON(503, gin.H{"detail": e.Error()})
		case errors.Is(e, identity.ErrInvalid), errors.Is(e, identity.ErrExpired), errors.Is(e, identity.ErrRevoked), errors.Is(e, identity.ErrReset):
			c.Header("WWW-Authenticate", "Bearer")
			c.JSON(401, gin.H{"detail": e.Error()})
		default:
			c.JSON(500, gin.H{"detail": "Check failed"})
		}
	})
}
