package controller

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/tasklist"
	"github.com/gin-gonic/gin"
	"net/url"
)

func TaskDetail(reader tasklist.Reader) gin.HandlerFunc {
	return func(c *gin.Context) {
		var issues []gin.H
		id := trackerInt(url.Values{"task_id": []string{c.Param("id")}}, "task_id", 0, &issues)
		if len(issues) > 0 {
			issues[0]["loc"] = []string{"path", "task_id"}
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if reader == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		detail, err := reader.TaskDetail(c.Request.Context(), int64(id))
		switch {
		case err != nil:
			c.JSON(500, gin.H{"detail": "Task detail query failed"})
		case detail == nil:
			c.JSON(404, gin.H{"detail": "Task not found"})
		default:
			c.JSON(200, detail)
		}
	}
}
