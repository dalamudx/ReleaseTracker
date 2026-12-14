package controller

import (
	"context"
	"database/sql"
	"errors"
	"net/url"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

type RecoveryCommands interface {
	PreviewKubeSnapshot(context.Context, string, int64, *int64, bool, recovery.Read) (recovery.Preview, error)
	SubmitKubeRollback(context.Context, string, int64, int64, string, recovery.Read) (recovery.Receipt, error)
}

// RegisterKubeRollback is live-admin only. Never register it on the frozen preview server.
func RegisterKubeRollback(r gin.IRoutes, store RecoveryCommands, read recovery.Read) {
	register := func(path string, preview bool) {
		r.POST(path, func(c *gin.Context) {
			token, ok := sessionToken(c, true)
			if !ok {
				return
			}
			var issues []gin.H
			eid := trackerInt(url.Values{"executor_id": []string{c.Param("id")}}, "executor_id", 0, &issues)
			for _, issue := range issues {
				issue["loc"] = []string{"path", "executor_id"}
			}
			body, bodyIssues := rollbackBody(c)
			if c.Writer.Written() {
				return
			}
			issues = append(issues, bodyIssues...)
			if len(issues) > 0 {
				c.JSON(422, gin.H{"detail": issues})
				return
			}
			if store == nil {
				c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
				return
			}
			ctx := c.Request.Context()
			reader := recovery.ScopedRead(read, body.Scope)
			var e error
			if preview {
				var v recovery.Preview
				v, e = store.PreviewKubeSnapshot(ctx, token, int64(eid), body.ID, body.Include, reader)
				if e == nil {
					out := gin.H{"snapshot_id": v.ID, "image_at_capture": v.Image, "integrity_status": v.Integrity, "snapshot_valid": v.Valid, "validation_error": v.Validation, "mutation_performed": false}
					if body.Include {
						out["configuration_diff"] = v.Diff
					}
					c.JSON(200, out)
					return
				}
			} else {
				id := int64(0)
				if body.ID != nil {
					id = *body.ID
				}
				var v recovery.Receipt
				v, e = store.SubmitKubeRollback(ctx, token, int64(eid), id, body.Fingerprint, reader)
				if e == nil {
					c.JSON(202, v)
					return
				}
			}
			switch {
			case errors.Is(e, taskmgmt.ErrExecutorMissing), errors.Is(e, taskmgmt.ErrSnapshotMissing):
				c.JSON(404, gin.H{"detail": e.Error()})
			case errors.Is(e, sql.ErrNoRows):
				c.JSON(404, gin.H{"detail": "Snapshot or executor not found"})
			case errors.Is(e, recovery.ErrReview):
				c.JSON(409, gin.H{"detail": recovery.ErrReview.Error()})
			default:
				deploymentPlanError(c, e)
			}
		})
	}
	register("/api/executors/:id/rollback/preview", true)
	register("/api/executors/:id/rollback", false)
}
