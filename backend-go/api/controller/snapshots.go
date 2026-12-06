package controller

import (
	"errors"
	"net/url"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

func RegisterSnapshotReads(r gin.IRoutes, store taskmgmt.SnapshotReader) {
	read := func(c *gin.Context) {
		token, ok := sessionToken(c, false)
		if !ok {
			return
		}
		var issues []gin.H
		values := url.Values{"executor_id": []string{c.Param("executor_id")}}
		executor := trackerInt(values, "executor_id", 0, &issues)
		var snapshot int
		detail := c.Param("snapshot_id") != ""
		if detail {
			values.Set("snapshot_id", c.Param("snapshot_id"))
			snapshot = trackerInt(values, "snapshot_id", 0, &issues)
		}
		for _, issue := range issues {
			issue["loc"].([]string)[0] = "path"
		}
		page, size := 1, 20
		if !detail {
			query := c.Request.URL.Query()
			page, size = trackerInt(query, "page", 1, &issues), trackerInt(query, "page_size", 20, &issues)
			for _, v := range []struct {
				key   string
				value int
			}{{"page", page}, {"page_size", size}} {
				if v.value < 1 {
					issues = append(issues, gin.H{"loc": []string{"query", v.key}, "input": *lastQuery(query, v.key), "type": "greater_than_equal", "msg": "Input should be greater than or equal to 1", "ctx": gin.H{"ge": 1}})
				}
				if v.key == "page_size" && v.value > 100 {
					issues = append(issues, gin.H{"loc": []string{"query", v.key}, "input": *lastQuery(query, v.key), "type": "less_than_equal", "msg": "Input should be less than or equal to 100", "ctx": gin.H{"le": 100}})
				}
			}
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if store == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		var result map[string]any
		var e error
		if detail {
			result, e = store.SnapshotDetail(c.Request.Context(), token, int64(executor), int64(snapshot))
		} else {
			result, e = store.SnapshotPage(c.Request.Context(), token, int64(executor), page, size)
		}
		switch {
		case e == nil:
			c.JSON(200, result)
		case errors.Is(e, taskmgmt.ErrExecutorMissing), errors.Is(e, taskmgmt.ErrSnapshotMissing):
			c.JSON(404, gin.H{"detail": e.Error()})
		default:
			deploymentPlanError(c, e)
		}
	}
	r.GET("/api/executors/:executor_id/snapshots", read)
	r.GET("/api/executors/:executor_id/snapshots/:snapshot_id", read)
}
