package middleware

import (
	"crypto/rand"
	"log/slog"
	"net/http"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/internal/diagnostic"
	"github.com/gin-gonic/gin"
)

// RecordRoute passes the matched template through nested Gin routers to Requests.
func RecordRoute(c *gin.Context) {
	c.Request.Pattern = c.FullPath()
}

// Requests records route templates, never caller-supplied IDs, paths, queries, headers or bodies.
func Requests(base *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		id := rand.Text()
		logger := base.With("component", "http", "request_id", id)
		ctx := diagnostic.WithLogger(c.Request.Context(), logger)
		c.Request = c.Request.WithContext(ctx)
		c.Header("X-Request-ID", id)
		RecordRoute(c)
		defer func() {
			method := c.Request.Method
			switch method {
			case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
			default:
				method = "OTHER"
			}
			logger := logger.With("route", c.Request.Pattern, "method", method, "duration_ms", float64(time.Since(start))/float64(time.Millisecond))
			if p := recover(); p != nil {
				logger.ErrorContext(ctx, "http.panic")
				if p == http.ErrAbortHandler || c.Writer.Written() {
					panic(http.ErrAbortHandler)
				}
				c.AbortWithStatusJSON(500, gin.H{"detail": "Internal Server Error"})
				return
			}
			status := c.Writer.Status()
			level := slog.LevelDebug
			if status >= 500 {
				level = slog.LevelError
			} else if status >= 400 {
				level = slog.LevelWarn
			}
			logger.Log(ctx, level, "http.request", "status", status)
		}()
		c.Next()
	}
}
