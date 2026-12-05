package controller

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/trackermgmt"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
)

// RegisterTrackerWrites is explicit: the frozen preview must never open a writer or mount these routes.
func RegisterTrackerWrites(r gin.IRoutes, a uc.Admin) {
	handler := func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		name := c.Param("tracker_name")
		var out any
		var e error
		code := 200
		switch c.Request.Method {
		case http.MethodDelete:
			out, e = a.Delete(c.Request.Context(), token, name)
		case http.MethodPost, http.MethodPut:
			if c.FullPath() == "/api/trackers/:tracker_name/check" {
				code = 202
				out, e = a.Check(c.Request.Context(), token, name)
			} else {
				var raw []byte
				raw, e = io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
				if e != nil {
					var large *http.MaxBytesError
					if errors.As(e, &large) {
						c.JSON(413, gin.H{"detail": "Tracker configuration is too large"})
					} else {
						c.JSON(400, gin.H{"detail": "Invalid request body"})
					}
					return
				}
				var existing *string
				if c.Request.Method == http.MethodPut {
					existing = &name
				}
				out, e = a.Save(c.Request.Context(), token, existing, raw)
			}
		}
		var conflict *uc.BoundSources
		var invalid *uc.Invalid
		switch {
		case e == nil:
			c.JSON(code, out)
		case errors.As(e, &conflict):
			c.JSON(409, gin.H{"detail": conflict.Error(), "executors": conflict.Executors})
		case errors.Is(e, uc.ErrHistoryInUse):
			c.JSON(409, gin.H{"detail": e.Error()})
		case errors.As(e, &invalid):
			c.JSON(422, gin.H{"detail": invalid.Error()})
		case errors.Is(e, uc.ErrMissing) && code != 202:
			c.JSON(404, gin.H{"detail": e.Error()})
		case errors.Is(e, uc.ErrMissing), errors.Is(e, uc.ErrDisabled), errors.Is(e, uc.ErrSources), errors.Is(e, uc.ErrDuplicate), errors.Is(e, uc.ErrRename):
			c.JSON(400, gin.H{"detail": e.Error()})
		case errors.Is(e, identity.ErrForbidden):
			c.JSON(403, gin.H{"detail": e.Error()})
		case errors.Is(e, identity.ErrUnavailable):
			c.JSON(503, gin.H{"detail": e.Error()})
		case errors.Is(e, identity.ErrInvalid), errors.Is(e, identity.ErrExpired), errors.Is(e, identity.ErrRevoked), errors.Is(e, identity.ErrReset):
			c.Header("WWW-Authenticate", "Bearer")
			c.JSON(401, gin.H{"detail": e.Error()})
		default:
			c.JSON(500, gin.H{"detail": "Tracker operation failed"})
		}
	}
	r.POST("/api/trackers/:tracker_name/check", handler)
	r.POST("/api/trackers", handler)
	r.PUT("/api/trackers/:tracker_name", handler)
	r.DELETE("/api/trackers/:tracker_name", handler)
}
