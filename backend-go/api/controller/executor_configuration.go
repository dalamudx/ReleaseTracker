package controller

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/gin-gonic/gin"
	"net/url"
)

// RegisterExecutorConfiguration is live-only; frozen sessions must not authorize runtime reads.
func RegisterExecutorConfiguration(r gin.IRoutes, store executormgmt.ConfigurationReader, read executormgmt.ImageRead) {
	r.GET("/api/executors/:executor_id/config", func(c *gin.Context) {
		token, ok := sessionToken(c, false)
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
		result, err := store.ExecutorConfiguration(c.Request.Context(), token, int64(id), read)
		switch {
		case errors.Is(err, executormgmt.ErrNotFound):
			c.JSON(404, gin.H{"detail": "Executor not found"})
		case err != nil:
			probeError(c, err)
		default:
			c.JSON(200, result)
		}
	})
}
