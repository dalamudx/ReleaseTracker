package controller

import (
	"errors"
	"net/url"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/gin-gonic/gin"
)

func ExecutorDetail(reader executormgmt.Reader) gin.HandlerFunc {
	return func(c *gin.Context) {
		var issues []gin.H
		id := trackerInt(url.Values{"executor_id": []string{c.Param("executor_id")}}, "executor_id", 0, &issues)
		for _, issue := range issues {
			issue["loc"] = []string{"path", "executor_id"}
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if reader == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		result, err := reader.Executor(c.Request.Context(), int64(id))
		switch {
		case errors.Is(err, executormgmt.ErrNotFound):
			c.JSON(404, gin.H{"detail": "Executor not found"})
		case err != nil:
			c.JSON(500, gin.H{"detail": "Executor detail query failed"})
		default:
			c.JSON(200, result)
		}
	}
}
