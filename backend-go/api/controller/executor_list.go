package controller

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/gin-gonic/gin"
)

func ExecutorList(reader executormgmt.Reader) gin.HandlerFunc {
	return func(c *gin.Context) {
		var issues []gin.H
		q := c.Request.URL.Query()
		skip, limit := trackerInt(q, "skip", 0, &issues), trackerInt(q, "limit", 20, &issues)
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if reader == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		search := ""
		if value := lastQuery(q, "search"); value != nil {
			search = *value
		}
		result, err := reader.Executors(c.Request.Context(), skip, limit, search)
		if err != nil {
			c.JSON(500, gin.H{"detail": "Executor list query failed"})
			return
		}
		c.JSON(200, result)
	}
}
