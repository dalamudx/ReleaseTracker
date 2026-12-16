package controller

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/trackermgmt"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
)

type spaListStore interface {
	ListDeploymentEnvironmentsPage(ctx context.Context, skip, limit int, search string) (map[string]any, error)
	ListRepositoryWebhooksPublic(ctx context.Context, baseEndpoint string) ([]map[string]any, error)
	ListGlobalReleasesPage(ctx context.Context, filter trackermgmt.HistoryFilter) (map[string]any, error)
	SystemBaseURL(ctx context.Context) (string, error)
}

// RegisterSPAListReads mounts admin read list routes used by the main SPA pages.
func RegisterSPAListReads(r gin.IRoutes, store spaListStore, access identity.Access) {
	r.GET("/api/deployment-environments", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		skip, _ := strconv.Atoi(c.DefaultQuery("skip", "0"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		res, err := store.ListDeploymentEnvironmentsPage(c.Request.Context(), skip, limit, c.Query("search"))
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
		q := c.Request.URL.Query()
		var issues []gin.H
		filter := trackermgmt.HistoryFilter{
			Skip:       trackerInt(q, "skip", 0, &issues),
			Limit:      trackerInt(q, "limit", 20, &issues),
			Tracker:    strings.TrimSpace(q.Get("tracker")),
			Search:     q.Get("search"),
			Recent:     q.Get("recent") == "true",
			SourceType: q.Get("source_type"),
			Prerelease: historyPrerelease(q, &issues),
			Channel:    lastQuery(q, "channel"),
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if q.Has("include_history") {
			c.JSON(400, gin.H{"detail": "`include_history` has been removed. `/api/releases` is history-only. Use `/api/trackers/{tracker_name}/releases/history` for tracker history, `/api/trackers/{tracker_name}/current` for current projection, or `/api/releases/latest` for latest current summaries."})
			return
		}
		if filter.Channel != nil && filter.Tracker == "" {
			c.JSON(400, gin.H{"detail": "`channel` filter requires `tracker` on `/api/releases` because channel definitions are tracker-local."})
			return
		}
		res, err := store.ListGlobalReleasesPage(c.Request.Context(), filter)
		if errors.Is(err, trackermgmt.ErrChannelNotFound) && filter.Channel != nil {
			c.JSON(400, gin.H{"detail": fmt.Sprintf("Tracker '%s' does not define channel '%s'.", filter.Tracker, *filter.Channel)})
			return
		}
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, res)
	})
}
