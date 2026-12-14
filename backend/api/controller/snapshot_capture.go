package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

type SnapshotCapture interface {
	CaptureSnapshot(context.Context, string, int64, string) (int64, error)
}

// RegisterSnapshotCapture is live-admin only, never mounted on the frozen preview server.
func RegisterSnapshotCapture(r gin.IRoutes, store SnapshotCapture) {
	r.POST("/api/executors/:id/snapshots", func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		executor, err := strconv.ParseInt(c.Param("id"), 10, 64)
		var body struct {
			Note string `json:"note"`
		}
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
		d.DisallowUnknownFields()
		if err != nil || executor <= 0 || d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || utf8.RuneCountInString(body.Note) > 256 {
			c.JSON(422, gin.H{"detail": "Invalid snapshot request"})
			return
		}
		if store == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		id, err := store.CaptureSnapshot(c.Request.Context(), token, executor, strings.TrimSpace(body.Note))
		switch {
		case err == nil:
			c.JSON(201, gin.H{"id": id})
		case errors.Is(err, taskmgmt.ErrExecutorMissing):
			c.JSON(404, gin.H{"detail": err.Error()})
		case errors.Is(err, taskmgmt.ErrSnapshotCapture):
			c.JSON(409, gin.H{"detail": err.Error()})
		default:
			deploymentPlanError(c, err)
		}
	})
}
