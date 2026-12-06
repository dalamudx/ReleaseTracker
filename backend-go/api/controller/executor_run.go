package controller

import (
	"errors"
	"net/url"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

// RegisterExecutorRuns is opt-in; frozen previews never expose enqueue operations.
func RegisterExecutorRuns(r gin.IRoutes, store taskmgmt.ExecutorRuns) {
	r.POST("/api/executors/:id/run", func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		var issues []gin.H
		id := trackerInt(url.Values{"executor_id": []string{c.Param("id")}}, "executor_id", 0, &issues)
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
		receipt, e := store.RunExecutor(c.Request.Context(), token, int64(id))
		switch {
		case e == nil:
			c.JSON(202, receipt)
		case errors.Is(e, taskmgmt.ErrExecutorMissing):
			c.JSON(404, gin.H{"detail": e.Error()})
		case errors.Is(e, taskmgmt.ErrExecutorDisabled), errors.Is(e, taskmgmt.ErrRunUnavailable), errors.Is(e, taskmgmt.ErrImageSourceRequired), errors.Is(e, taskmgmt.ErrChooseImageSource), errors.Is(e, taskmgmt.ErrNoManualTarget):
			c.JSON(400, gin.H{"detail": e.Error()})
		default:
			deploymentPlanError(c, e)
		}
	})
}
