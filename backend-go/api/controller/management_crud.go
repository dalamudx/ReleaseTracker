package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

type managementCRUDStore interface {
	ResolveTask(ctx context.Context, taskID int64, actorUsername string) error
	SaveRepositoryWebhook(ctx context.Context, hookID *string, in executormgmt.RepositoryWebhookInput, baseEndpoint string) (map[string]any, error)
	DeleteRepositoryWebhook(ctx context.Context, hookID string) error
	ListRepositoryWebhookDeliveries(ctx context.Context, hookID string) ([]map[string]any, error)
	SystemBaseURL(ctx context.Context) (string, error)
	GetRuntimeConnectionPublic(ctx context.Context, id int64) (map[string]any, error)
	CreateRuntimeConnection(ctx context.Context, in executormgmt.RuntimeConnectionInput) (int64, error)
	UpdateRuntimeConnection(ctx context.Context, id int64, in executormgmt.RuntimeConnectionInput) (string, error)
	DeleteRuntimeConnection(ctx context.Context, id int64) (string, error)
	MaterializeSSHProbe(ctx context.Context, raw map[string]any) (runtimeconn.Material, *runtimeconn.Material, error)
}

func writeCRUDError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, executormgmt.ErrNotFound):
		c.JSON(404, gin.H{"detail": strings.TrimPrefix(err.Error(), executormgmt.ErrNotFound.Error()+": ")})
	case errors.Is(err, executormgmt.ErrConflict):
		c.JSON(409, gin.H{"detail": strings.TrimPrefix(err.Error(), executormgmt.ErrConflict.Error()+": ")})
	case errors.Is(err, executormgmt.ErrInvalidInput):
		c.JSON(400, gin.H{"detail": strings.TrimPrefix(err.Error(), executormgmt.ErrInvalidInput.Error()+": ")})
	default:
		c.JSON(500, gin.H{"detail": "Internal server error"})
	}
}

func webhookBaseEndpoint(c *gin.Context, store managementCRUDStore) string {
	baseURL, _ := store.SystemBaseURL(c.Request.Context())
	baseURL = strings.TrimSpace(baseURL)
	if baseURL != "" {
		return baseURL
	}
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host
}

// RegisterManagementCRUD mounts task resolve, repository webhook CRUD/deliveries, and runtime connection CRUD + SSH probe routes.
func RegisterManagementCRUD(
	r gin.IRoutes,
	store managementCRUDStore,
	access identity.Access,
	sshHostKey func(ctx context.Context, host string, port int) (map[string]any, error),
	sshTest func(ctx context.Context, target runtimeconn.Material, proxy *runtimeconn.Material) (map[string]any, error),
) {
	// 1. Task manual resolution
	r.POST("/api/tasks/:id/resolve", func(c *gin.Context) {
		user, ok := requireAdminForOIDC(c, access, true)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"detail": "Invalid task ID"})
			return
		}
		var body struct {
			RemoteStopped bool `json:"remote_stopped"`
			StateVerified bool `json:"state_verified"`
		}
		if err := c.ShouldBindJSON(&body); err != nil || !body.RemoteStopped || !body.StateVerified {
			c.JSON(422, gin.H{"detail": "remote_stopped and state_verified must both be true"})
			return
		}
		if err := store.ResolveTask(c.Request.Context(), id, user.Username); err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, gin.H{"status": "failed"})
	})

	// 2. Repository Webhooks CRUD & deliveries
	saveWebhook := func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var in executormgmt.RepositoryWebhookInput
		in.AuthMode, in.Release, in.Workflow = "hmac", true, true
		in.Branches, in.Workflows, in.Linked = []string{}, []string{}, []int64{}
		decoder := json.NewDecoder(c.Request.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&in); err != nil || decoder.Decode(new(any)) != io.EOF || in.Branches == nil || in.Workflows == nil || in.Linked == nil {
			c.JSON(400, gin.H{"detail": "Invalid JSON payload"})
			return
		}
		var hookID *string
		status := 201
		if id := c.Param("hook_id"); id != "" {
			hookID, status = &id, 200
		}
		out, err := store.SaveRepositoryWebhook(c.Request.Context(), hookID, in, webhookBaseEndpoint(c, store))
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(status, out)
	}
	r.POST("/api/webhooks/repositories", saveWebhook)
	r.PUT("/api/webhooks/repositories/:hook_id", saveWebhook)

	r.DELETE("/api/webhooks/repositories/:hook_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		if err := store.DeleteRepositoryWebhook(c.Request.Context(), c.Param("hook_id")); err != nil {
			writeCRUDError(c, err)
			return
		}
		c.Status(204)
	})

	r.GET("/api/webhooks/repositories/:hook_id/deliveries", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		items, err := store.ListRepositoryWebhookDeliveries(c.Request.Context(), c.Param("hook_id"))
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, items)
	})

	// 3. Runtime Connections CRUD + SSH host-key / test
	r.GET("/api/runtime-connections/:runtime_connection_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("runtime_connection_id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"detail": "Invalid runtime connection ID"})
			return
		}
		item, err := store.GetRuntimeConnectionPublic(c.Request.Context(), id)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, item)
	})

	r.POST("/api/runtime-connections", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var in executormgmt.RuntimeConnectionInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(400, gin.H{"detail": "Invalid JSON payload"})
			return
		}
		id, err := store.CreateRuntimeConnection(c.Request.Context(), in)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, gin.H{"message": "Runtime connection " + strings.TrimSpace(in.Name) + " created", "id": id})
	})

	r.PUT("/api/runtime-connections/:runtime_connection_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("runtime_connection_id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"detail": "Invalid runtime connection ID"})
			return
		}
		var in executormgmt.RuntimeConnectionInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(400, gin.H{"detail": "Invalid JSON payload"})
			return
		}
		name, err := store.UpdateRuntimeConnection(c.Request.Context(), id, in)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, gin.H{"message": "Runtime connection " + name + " updated", "updated_at": time.Now().UTC().Format("2006-01-02T15:04:05")})
	})

	r.DELETE("/api/runtime-connections/:runtime_connection_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("runtime_connection_id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"detail": "Invalid runtime connection ID"})
			return
		}
		name, err := store.DeleteRuntimeConnection(c.Request.Context(), id)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		c.JSON(200, gin.H{"message": "Runtime connection " + name + " deleted"})
	})

	r.POST("/api/runtime-connections/ssh/host-key", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var raw map[string]any
		if err := c.ShouldBindJSON(&raw); err != nil {
			c.JSON(400, gin.H{"detail": "Invalid JSON payload"})
			return
		}
		cfg, _ := raw["config"].(map[string]any)
		if cfg == nil {
			cfg = raw
		}
		host, _ := cfg["host"].(string)
		port := 22
		if pv, ok := cfg["port"].(float64); ok && pv > 0 {
			port = int(pv)
		}
		out, err := sshHostKey(c.Request.Context(), host, port)
		if err != nil {
			c.JSON(400, gin.H{"detail": err.Error()})
			return
		}
		c.JSON(200, out)
	})

	r.POST("/api/runtime-connections/ssh/test", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var raw map[string]any
		decoder := json.NewDecoder(c.Request.Body)
		decoder.UseNumber()
		if err := decoder.Decode(&raw); err != nil {
			c.JSON(400, gin.H{"detail": "Invalid JSON payload"})
			return
		}
		target, proxy, err := store.MaterializeSSHProbe(c.Request.Context(), raw)
		if err != nil {
			writeCRUDError(c, err)
			return
		}
		out, err := sshTest(c.Request.Context(), target, proxy)
		if err != nil {
			c.JSON(400, gin.H{"detail": err.Error()})
			return
		}
		c.JSON(200, out)
	})
}
