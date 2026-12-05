package controller

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/gin-gonic/gin"
	"net/url"
)

func ExecutorHistory(reader executormgmt.Reader) gin.HandlerFunc {
	return func(c *gin.Context) {
		var issues []gin.H
		id := trackerInt(url.Values{"executor_id": []string{c.Param("executor_id")}}, "executor_id", 0, &issues)
		for _, issue := range issues {
			issue["loc"] = []string{"path", "executor_id"}
		}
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
		status, search := "", ""
		if v := lastQuery(q, "status"); v != nil {
			status = *v
		}
		if v := lastQuery(q, "search"); v != nil {
			search = *v
		}
		result, e := reader.ExecutorHistory(c.Request.Context(), int64(id), skip, limit, status, search)
		switch {
		case errors.Is(e, executormgmt.ErrNotFound):
			c.JSON(404, gin.H{"detail": "Executor not found"})
		case e != nil:
			c.JSON(500, gin.H{"detail": "Executor history query failed"})
		default:
			c.JSON(200, result)
		}
	}
}
