package controller

import (
	"context"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

type spaListStore interface {
	ListRuntimeConnectionsPage(ctx context.Context, skip, limit int, search string) (map[string]any, error)
	ListRepositoryWebhooksPublic(ctx context.Context, baseEndpoint string) ([]map[string]any, error)
	ListGlobalReleasesPage(ctx context.Context, skip, limit int, tracker, search string) (map[string]any, error)
	SystemBaseURL(ctx context.Context) (string, error)
}

// RegisterSPAListReads mounts admin read list routes used by the main SPA pages.
func RegisterSPAListReads(r gin.IRoutes, store spaListStore, access identity.Access) {
	r.GET("/api/runtime-connections", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		skip, _ := strconv.Atoi(c.DefaultQuery("skip", "0"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		res, err := store.ListRuntimeConnectionsPage(c.Request.Context(), skip, limit, c.Query("search"))
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, res)
	})

	r.GET("/api/webhooks/repositories", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		baseURL, _ := store.SystemBaseURL(c.Request.Context())
		baseURL = strings.TrimSpace(baseURL)
		if baseURL == "" {
			scheme := "http"
			if c.Request.TLS != nil {
				scheme = "https"
			}
			baseURL = scheme + "://" + c.Request.Host
		}
		items, err := store.ListRepositoryWebhooksPublic(c.Request.Context(), baseURL)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, items)
	})

	r.GET("/api/releases", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		skip, _ := strconv.Atoi(c.DefaultQuery("skip", "0"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		res, err := store.ListGlobalReleasesPage(c.Request.Context(), skip, limit, c.Query("tracker"), c.Query("search"))
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, res)
	})
}
