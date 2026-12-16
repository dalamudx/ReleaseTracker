package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
	"github.com/gin-gonic/gin"
)

// RegisterTaskCommands is explicitly mounted only with a live authenticated writer.
func RegisterTaskCommands(r gin.IRoutes, store taskmgmt.Commands) {
	for _, action := range []string{"cancel", "run-now", "retry", "recheck", "baseline/recheck", "resolve-failure"} {
		r.POST("/api/tasks/:id/"+action, func(c *gin.Context) {
			token, ok := sessionToken(c, true)
			if !ok {
				return
			}
			var issues []gin.H
			id := trackerInt(url.Values{"task_id": []string{c.Param("id")}}, "task_id", 0, &issues)
			for _, issue := range issues {
				issue["loc"] = []string{"path", "task_id"}
			}
			if len(issues) > 0 {
				c.JSON(422, gin.H{"detail": issues})
				return
			}
			if store == nil {
				c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
				return
			}
			code := 200
			var body any
			var e error
			if action == "cancel" {
				var cancelled bool
				cancelled, e = store.CancelTask(c.Request.Context(), token, int64(id))
				if e == nil && !cancelled {
					e = taskmgmt.ErrNotCancellable
				}
				body = gin.H{"status": "cancelled"}
			} else if action == "run-now" {
				code = 202
				e = store.RunTaskNow(c.Request.Context(), token, int64(id))
				body = taskmgmt.Receipt{ID: int64(id), State: "queued"}
			} else if action == "recheck" {
				code = 202
				body, e = store.RecheckReadiness(c.Request.Context(), token, int64(id))
			} else if action == "resolve-failure" {
				var input *struct {
					Note string `json:"note"`
				}
				d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
				d.DisallowUnknownFields()
				if d.Decode(&input) != nil || input == nil || d.Decode(new(any)) != io.EOF || len([]rune(input.Note)) > 500 {
					c.JSON(422, gin.H{"detail": "Expected an optional note of up to 500 characters"})
					return
				}
				e = store.ResolveFailure(c.Request.Context(), token, int64(id), input.Note)
				body = gin.H{"status": "resolved"}
			} else if action == "baseline/recheck" {
				e = store.RecheckBaseline(c.Request.Context(), token, int64(id))
				body = gin.H{"status": "pending"}
			} else {
				code = 202
				body, e = store.RetryFetchTask(c.Request.Context(), token, int64(id))
			}
			switch {
			case errors.Is(e, identity.ErrForbidden):
				c.JSON(403, gin.H{"detail": e.Error()})
			case errors.Is(e, identity.ErrUnavailable):
				c.JSON(503, gin.H{"detail": e.Error()})
			case errors.Is(e, identity.ErrInvalid), errors.Is(e, identity.ErrExpired), errors.Is(e, identity.ErrRevoked), errors.Is(e, identity.ErrReset):
				c.Header("WWW-Authenticate", "Bearer")
				c.JSON(401, gin.H{"detail": e.Error()})
			case errors.Is(e, taskmgmt.ErrMissing):
				c.JSON(404, gin.H{"detail": e.Error()})
			case errors.Is(e, taskmgmt.ErrFailureClosed), errors.Is(e, taskmgmt.ErrBaselineRecheck), errors.Is(e, taskmgmt.ErrReadinessUnavailable), errors.Is(e, taskmgmt.ErrReadinessRecheck), errors.Is(e, taskmgmt.ErrReadinessExecutor):
				c.JSON(409, gin.H{"detail": e.Error()})
			case errors.Is(e, taskmgmt.ErrRunNow), errors.Is(e, taskmgmt.ErrRunNowStale), errors.Is(e, taskmgmt.ErrNotCancellable), errors.Is(e, taskmgmt.ErrNotRetryable), errors.Is(e, trackermgmt.ErrMissing), errors.Is(e, trackermgmt.ErrDisabled), errors.Is(e, trackermgmt.ErrSources):
				c.JSON(409, gin.H{"detail": e.Error()})
			case e != nil:
				c.JSON(500, gin.H{"detail": "Task operation failed"})
			default:
				c.JSON(code, body)
			}
		})
	}
}
