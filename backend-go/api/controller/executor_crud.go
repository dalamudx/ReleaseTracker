package controller

import (
	"context"
	"strconv"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

type executorCRUDStore interface {
	CreateExecutor(ctx context.Context, in executormgmt.ExecutorInput) (map[string]any, error)
	UpdateExecutor(ctx context.Context, id int64, in executormgmt.ExecutorInput) (map[string]any, error)
	DeleteExecutor(ctx context.Context, id int64) (string, error)
	PreviewExecutorConfiguration(ctx context.Context, executorID *int64, cfg executormgmt.ExecutorInput, readImages executormgmt.ImageRead) (map[string]any, error)
	AnalyzeSSHCompose(ctx context.Context, connID int64, target map[string]any, analyze func(context.Context, runtimeconn.Material, *runtimeconn.Material, map[string]any) (map[string]any, error)) (map[string]any, error)
	PreviewSSHExecutor(ctx context.Context, executorID int64, analyze func(context.Context, runtimeconn.Material, *runtimeconn.Material, map[string]any) (map[string]any, error)) (map[string]any, error)
	EnqueueSSHRecovery(ctx context.Context, executorID, snapshotID int64, action string) (map[string]any, error)
}

// RegisterExecutorCRUD mounts executor CRUD, configuration preview, SSH compose analyze, and SSH preview/recover routes.
func RegisterExecutorCRUD(
	r gin.IRoutes,
	store executorCRUDStore,
	access identity.Access,
	readImages executormgmt.ImageRead,
	sshAnalyze func(context.Context, runtimeconn.Material, *runtimeconn.Material, map[string]any) (map[string]any, error),
) {
	r.POST("/api/executors", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var in executormgmt.ExecutorInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(400, gin.H{"detail": "Invalid JSON payload"})
			return
		}
		out, err := store.CreateExecutor(c.Request.Context(), in)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, out)
	})

	r.PUT("/api/executors/:id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"detail": "Invalid executor ID"})
			return
		}
		var in executormgmt.ExecutorInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(400, gin.H{"detail": "Invalid JSON payload"})
			return
		}
		out, err := store.UpdateExecutor(c.Request.Context(), id, in)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, out)
	})

	r.DELETE("/api/executors/:executor_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("executor_id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"detail": "Invalid executor ID"})
			return
		}
		name, err := store.DeleteExecutor(c.Request.Context(), id)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, gin.H{"message": "Executor " + name + " deleted"})
	})

	r.POST("/api/executors/configuration-preview", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var body struct {
			ExecutorID    *int64                     `json:"executor_id"`
			Configuration executormgmt.ExecutorInput `json:"configuration"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(400, gin.H{"detail": "Invalid JSON payload"})
			return
		}
		out, err := store.PreviewExecutorConfiguration(c.Request.Context(), body.ExecutorID, body.Configuration, readImages)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, out)
	})

	r.POST("/api/executors/ssh/compose/analyze", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var body struct {
			RuntimeConnectionID int64          `json:"runtime_connection_id"`
			Target              map[string]any `json:"target"`
		}
		if err := c.ShouldBindJSON(&body); err != nil || body.RuntimeConnectionID <= 0 || body.Target == nil {
			c.JSON(400, gin.H{"detail": "runtime_connection_id and target are required"})
			return
		}
		out, err := store.AnalyzeSSHCompose(c.Request.Context(), body.RuntimeConnectionID, body.Target, sshAnalyze)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, out)
	})

	r.POST("/api/executors/:id/ssh/preview", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"detail": "Invalid executor ID"})
			return
		}
		out, err := store.PreviewSSHExecutor(c.Request.Context(), id, sshAnalyze)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, out)
	})

	r.POST("/api/executors/:id/ssh/recover", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"detail": "Invalid executor ID"})
			return
		}
		var body struct {
			SnapshotID int64  `json:"snapshot_id"`
			Action     string `json:"action"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(400, gin.H{"detail": "Invalid JSON payload"})
			return
		}
		out, err := store.EnqueueSSHRecovery(c.Request.Context(), id, body.SnapshotID, body.Action)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(202, out)
	})
}