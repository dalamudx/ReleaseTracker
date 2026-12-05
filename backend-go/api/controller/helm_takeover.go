package controller

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"strconv"
)

type HelmTakeoverStore interface {
	ReviewHelmTakeover(context.Context, string, int64, *string, deployplan.HelmTakeoverRead) (deployplan.HelmTakeoverPreview, error)
}

// RegisterHelmTakeover is live-admin only. Both calls re-read the server-bound release; neither runs an upgrade.
func RegisterHelmTakeover(r gin.IRoutes, s HelmTakeoverStore, read deployplan.HelmTakeoverRead) {
	for _, action := range []string{"preview", "confirm"} {
		r.POST("/api/tasks/:id/helm-takeover/"+action, func(c *gin.Context) {
			token, ok := sessionToken(c, true)
			if !ok {
				return
			}
			id, e := strconv.ParseInt(c.Param("id"), 10, 64)
			if e != nil || id <= 0 {
				c.JSON(400, gin.H{"detail": "Invalid task ID"})
				return
			}
			d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2048))
			d.DisallowUnknownFields()
			var body struct {
				Fingerprint *string `json:"review_fingerprint"`
			}
			e = d.Decode(&body)
			if e != nil && !(e == io.EOF && action == "preview") || d.Decode(new(any)) != io.EOF || (body.Fingerprint == nil) != (action == "preview") {
				c.JSON(400, gin.H{"detail": "Invalid Helm takeover request"})
				return
			}
			out, e := s.ReviewHelmTakeover(c.Request.Context(), token, id, body.Fingerprint, read)
			switch {
			case e == nil:
				c.JSON(200, out)
			case errors.Is(e, identity.ErrInvalid), errors.Is(e, identity.ErrExpired), errors.Is(e, identity.ErrRevoked), errors.Is(e, identity.ErrReset):
				c.Header("WWW-Authenticate", "Bearer")
				c.JSON(401, gin.H{"detail": e.Error()})
			case errors.Is(e, identity.ErrForbidden):
				c.JSON(403, gin.H{"detail": e.Error()})
			case errors.Is(e, identity.ErrUnavailable):
				c.JSON(503, gin.H{"detail": e.Error()})
			case errors.Is(e, sql.ErrNoRows):
				c.JSON(409, gin.H{"detail": "No current reviewable Helm task"})
			default:
				c.JSON(409, gin.H{"detail": "Cannot confirm this installation. Preview the selected chart again before reapplying it."})
			}
		})
	}
}
