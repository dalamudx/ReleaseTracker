package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
	"github.com/gin-gonic/gin"
)

func RegisterSourcePreview(r gin.IRoutes, access identity.Access, preview uc.SourcePreview) {
	r.POST("/api/trackers/source-preview", PreviewAccess(access), func(c *gin.Context) {
		raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
		if err != nil {
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				c.JSON(413, gin.H{"detail": "Tracker configuration is too large"})
			} else {
				c.JSON(400, gin.H{"detail": "Invalid request body"})
			}
			return
		}
		out, err := preview.Run(c.Request.Context(), raw)
		var invalid *uc.Invalid
		var failure *uc.PreviewFailure
		switch {
		case err == nil:
			c.JSON(200, out)
		case errors.As(err, &invalid):
			c.JSON(422, gin.H{"detail": invalid.Error()})
		case errors.As(err, &failure):
			c.JSON(502, failure)
		default:
			c.JSON(500, gin.H{"detail": "Source preview failed"})
		}
	})
}
