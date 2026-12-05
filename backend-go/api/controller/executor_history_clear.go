package controller

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
	"net/url"
)

type ExecutorHistoryStore interface {
	ClearExecutorHistory(context.Context, string, int64) (int64, error)
}

// RegisterExecutorHistoryWrites is never mounted on the frozen preview.
func RegisterExecutorHistoryWrites(r gin.IRoutes, store ExecutorHistoryStore) {
	r.DELETE("/api/executors/:executor_id/history", func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		var issues []gin.H
		id := trackerInt(url.Values{"executor_id": []string{c.Param("executor_id")}}, "executor_id", 0, &issues)
		for _, issue := range issues {
			issue["loc"] = []string{"path", "executor_id"}
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if store == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		deleted, e := store.ClearExecutorHistory(c.Request.Context(), token, int64(id))
		switch {
		case e == nil:
			c.JSON(200, gin.H{"message": "Execution history cleared", "deleted": deleted})
		case errors.Is(e, executormgmt.ErrNotFound):
			c.JSON(404, gin.H{"detail": "Executor not found"})
		case errors.Is(e, identity.ErrForbidden):
			c.JSON(403, gin.H{"detail": e.Error()})
		case errors.Is(e, identity.ErrUnavailable):
			c.JSON(503, gin.H{"detail": e.Error()})
		case errors.Is(e, identity.ErrInvalid), errors.Is(e, identity.ErrExpired), errors.Is(e, identity.ErrRevoked), errors.Is(e, identity.ErrReset):
			c.Header("WWW-Authenticate", "Bearer")
			c.JSON(401, gin.H{"detail": e.Error()})
		default:
			c.JSON(500, gin.H{"detail": "Executor history cleanup failed"})
		}
	})
}
