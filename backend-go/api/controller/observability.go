package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/observability"
	"github.com/gin-gonic/gin"
)

type observabilityStore interface {
	GetReleaseStats(context.Context, time.Time) (observability.ReleaseStats, error)
	GetMetricsTokenDigest(context.Context) (string, error)
	ReadMetricsToken(context.Context) (observability.TokenState, error)
	SaveMetricsToken(context.Context, string) (bool, error)
	CollectMetricsSnapshot(context.Context, time.Time) (observability.Snapshot, error)
}

type taskClearStore interface {
	ClearFinishedTasks(context.Context, *float64, []observability.ReadTaskCursor) (int64, error)
}

type ObservabilityOptions struct {
	Now           func() time.Time
	ScrapeTimeout time.Duration
	Backup        *observability.BackupCounters
}

func RegisterObservability(r gin.IRoutes, store observabilityStore, access identity.Access, opts ObservabilityOptions) {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	timeout := opts.ScrapeTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	r.GET("/api/stats", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		if store == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		stats, err := store.GetReleaseStats(c.Request.Context(), nowFn())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, stats)
	})

	r.GET("/api/settings/metrics-token", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		if store == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		c.Header("Cache-Control", "no-store")
		state, err := store.ReadMetricsToken(c.Request.Context())
		if err != nil {
			c.JSON(500, gin.H{"detail": "Metrics credential unavailable"})
			return
		}
		c.JSON(200, state)
	})

	r.PUT("/api/settings/metrics-token", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		if store == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		// Read manually so rejected credentials are never echoed in validation errors.
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 32768))
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
			return
		}
		if err != nil {
			c.JSON(400, gin.H{"detail": observability.ErrTokenNotString.Error()})
			return
		}
		var payload map[string]any
		if json.Unmarshal(body, &payload) != nil || payload == nil {
			c.JSON(400, gin.H{"detail": observability.ErrTokenNotString.Error()})
			return
		}
		rawToken, ok := payload["token"].(string)
		if !ok {
			c.JSON(400, gin.H{"detail": observability.ErrTokenNotString.Error()})
			return
		}
		configured, err := store.SaveMetricsToken(c.Request.Context(), rawToken)
		if err != nil {
			if errors.Is(err, observability.ErrInvalidToken) {
				c.JSON(400, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, observability.TokenState{Configured: configured})
	})

	r.GET("/metrics", func(c *gin.Context) {
		if store == nil {
			c.JSON(503, gin.H{"detail": "Storage unavailable"})
			return
		}
		digest, err := store.GetMetricsTokenDigest(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": "Storage unavailable"})
			return
		}
		if digest == "" {
			c.JSON(404, gin.H{"detail": "Not found"})
			return
		}
		auth := c.GetHeader("Authorization")
		scheme, supplied, _ := strings.Cut(auth, " ")
		if !strings.EqualFold(scheme, "bearer") || !observability.Matches(digest, strings.TrimSpace(supplied)) {
			c.Header("WWW-Authenticate", "Bearer")
			c.JSON(401, gin.H{"detail": "Invalid metrics credential"})
			return
		}
		scrapeCtx, cancel := context.WithTimeout(c.Request.Context(), timeout)
		defer cancel()
		now := nowFn()
		snap, err := store.CollectMetricsSnapshot(scrapeCtx, now)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(scrapeCtx.Err(), context.DeadlineExceeded) {
				c.JSON(503, gin.H{"detail": "Metrics collection timed out"})
				return
			}
			c.JSON(503, gin.H{"detail": "Storage unavailable"})
			return
		}
		out := observability.RenderPrometheus(snap, float64(now.UnixMicro())/1e6, opts.Backup)
		c.Header("Cache-Control", "no-store")
		c.Data(200, "text/plain; version=0.0.4; charset=utf-8", []byte(out))
	})
}

func RegisterTaskClear(r gin.IRoutes, store taskClearStore, access identity.Access) {
	r.POST("/api/tasks/clear", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var settledBefore *float64
		if raw := lastQuery(c.Request.URL.Query(), "settled_before"); raw != nil {
			v, err := strconv.ParseFloat(strings.TrimSpace(*raw), 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
				c.JSON(422, gin.H{"detail": "Invalid settled_before"})
				return
			}
			settledBefore = &v
		}
		var readTasks []observability.ReadTaskCursor
		if c.Request.Body != nil {
			rawBody, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 32768))
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				c.JSON(413, gin.H{"detail": "Request body too large"})
				return
			}
			if err != nil {
				c.JSON(422, gin.H{"detail": "Invalid clear request"})
				return
			}
			trimmed := strings.TrimSpace(string(rawBody))
			if trimmed != "" && trimmed != "null" {
				var req struct {
					ReadTasks []struct {
						ID        *int64   `json:"id"`
						UpdatedAt *float64 `json:"updated_at"`
					} `json:"read_tasks"`
				}
				if json.Unmarshal(rawBody, &req) != nil || req.ReadTasks == nil {
					c.JSON(422, gin.H{"detail": "Invalid clear request"})
					return
				}
				if len(req.ReadTasks) > 100 {
					c.JSON(422, gin.H{"detail": "Too many read_tasks"})
					return
				}
				readTasks = make([]observability.ReadTaskCursor, 0, len(req.ReadTasks))
				for _, item := range req.ReadTasks {
					if item.ID == nil || *item.ID <= 0 || item.UpdatedAt == nil || math.IsNaN(*item.UpdatedAt) || math.IsInf(*item.UpdatedAt, 0) || *item.UpdatedAt < 0 {
						c.JSON(422, gin.H{"detail": "Invalid read_tasks entry"})
						return
					}
					readTasks = append(readTasks, observability.ReadTaskCursor{
						ID:        *item.ID,
						UpdatedAt: *item.UpdatedAt,
					})
				}
			}
		}
		if store == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		cleared, err := store.ClearFinishedTasks(c.Request.Context(), settledBefore, readTasks)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, gin.H{"cleared": cleared})
	})
}
