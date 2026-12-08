package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/policy"
	"github.com/gin-gonic/gin"
)

type settingsStore interface {
	ListSettings(context.Context) ([]policy.SettingItem, error)
	SaveSetting(context.Context, string, string) (policy.SettingItem, error)
	DeleteSetting(context.Context, string) error
}

type settingsCleanupStore interface {
	CleanupReleaseHistory(context.Context, *int, bool) (policy.ReleaseHistoryCleanupResult, error)
	CleanupSnapshotHistory(context.Context) (policy.SnapshotHistoryCleanupResult, error)
}

func RegisterSettings(r gin.IRoutes, store settingsStore, access identity.Access) {
	r.GET("/api/settings", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		items, err := store.ListSettings(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, items)
	})

	r.POST("/api/settings", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var in struct {
			Key       *string `json:"key"`
			Value     *string `json:"value"`
			UpdatedAt *string `json:"updated_at"`
		}
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 32768))
		err := d.Decode(&in)
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
			return
		}
		if err != nil || d.Decode(new(any)) != io.EOF || in.Key == nil || in.Value == nil {
			c.JSON(422, gin.H{"detail": "Invalid setting request"})
			return
		}
		item, err := store.SaveSetting(c.Request.Context(), *in.Key, *in.Value)
		if err != nil {
			switch {
			case errors.Is(err, policy.ErrReservedSetting):
				c.JSON(403, gin.H{"detail": err.Error()})
			case errors.Is(err, policy.ErrRemovedSetting), errors.Is(err, policy.ErrInvalidSetting):
				c.JSON(400, gin.H{"detail": err.Error()})
			default:
				c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			}
			return
		}
		c.JSON(200, item)
	})

	r.DELETE("/api/settings/:key", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		if err := store.DeleteSetting(c.Request.Context(), c.Param("key")); err != nil {
			if errors.Is(err, policy.ErrReservedSetting) {
				c.JSON(403, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, gin.H{"message": "Setting deleted"})
	})

	r.POST("/api/settings/actions/cleanup-release-history", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		cleaner, ok := store.(settingsCleanupStore)
		if !ok {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		res, err := cleaner.CleanupReleaseHistory(c.Request.Context(), nil, true)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, res)
	})

	r.POST("/api/settings/actions/cleanup-snapshot-history", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		cleaner, ok := store.(settingsCleanupStore)
		if !ok {
			c.JSON(503, gin.H{"detail": "Snapshot cleanup service is not initialized"})
			return
		}
		res, err := cleaner.CleanupSnapshotHistory(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, res)
	})
}
