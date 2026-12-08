package controller

import (
	"errors"
	"net/url"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

// RegisterSnapshotLocks is opt-in and never mounted on a frozen preview.
func RegisterSnapshotLocks(r gin.IRoutes, store taskmgmt.SnapshotLocks) {
	for _, action := range []string{"lock", "unlock"} {
		r.POST("/api/executors/:id/snapshots/:snapshot_id/"+action, func(c *gin.Context) {
			token, ok := sessionToken(c, true)
			if !ok {
				return
			}
			var issues []gin.H
			values := url.Values{"executor_id": []string{c.Param("id")}, "snapshot_id": []string{c.Param("snapshot_id")}}
			executor := trackerInt(values, "executor_id", 0, &issues)
			snapshot := trackerInt(values, "snapshot_id", 0, &issues)
			for _, issue := range issues {
				issue["loc"].([]string)[0] = "path"
			}
			if len(issues) > 0 {
				c.JSON(422, gin.H{"detail": issues})
				return
			}
			if store == nil {
				c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
				return
			}
			locked := action == "lock"
			e := store.SetSnapshotLocked(c.Request.Context(), token, int64(executor), int64(snapshot), locked)
			switch {
			case e == nil:
				c.JSON(200, gin.H{"message": "Snapshot " + action + "ed", "locked": locked})
			case errors.Is(e, taskmgmt.ErrExecutorMissing), errors.Is(e, taskmgmt.ErrSnapshotMissing):
				c.JSON(404, gin.H{"detail": e.Error()})
			case errors.Is(e, taskmgmt.ErrSnapshotRecoveryRequired):
				c.JSON(409, gin.H{"detail": e.Error()})
			default:
				deploymentPlanError(c, e)
			}
		})
	}

	r.DELETE("/api/executors/:executor_id/snapshots/:snapshot_id", func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		var issues []gin.H
		values := url.Values{"executor_id": []string{c.Param("executor_id")}, "snapshot_id": []string{c.Param("snapshot_id")}}
		executor := trackerInt(values, "executor_id", 0, &issues)
		snapshot := trackerInt(values, "snapshot_id", 0, &issues)
		for _, issue := range issues {
			issue["loc"].([]string)[0] = "path"
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		deleter, ok := store.(taskmgmt.SnapshotDeleter)
		if !ok {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		e := deleter.DeleteExecutorSnapshot(c.Request.Context(), token, int64(executor), int64(snapshot))
		switch {
		case e == nil:
			c.JSON(200, gin.H{"message": "Snapshot deleted", "deleted": 1})
		case errors.Is(e, taskmgmt.ErrExecutorMissing), errors.Is(e, taskmgmt.ErrSnapshotMissing):
			c.JSON(404, gin.H{"detail": e.Error()})
		case errors.Is(e, taskmgmt.ErrSnapshotLocked), errors.Is(e, taskmgmt.ErrSnapshotInUse):
			c.JSON(409, gin.H{"detail": e.Error()})
		default:
			deploymentPlanError(c, e)
		}
	})
}
