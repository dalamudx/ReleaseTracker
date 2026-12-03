package middleware

import (
	"crypto/rand"
	"log/slog"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend-go/internal/diagnostic"
	"github.com/gin-gonic/gin"
)

// Requests records route templates, never caller-supplied IDs, paths, queries, headers or bodies.
func Requests(base *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := rand.Text()
		logger := base.With("component", "http", "request_id", id)
		ctx := diagnostic.WithLogger(c.Request.Context(), logger)
		c.Request = c.Request.WithContext(ctx)
		c.Header("X-Request-ID", id)
		defer func() {
			if p := recover(); p != nil {
				logger.ErrorContext(ctx, "http.panic", "route", c.FullPath())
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
			logger.Log(ctx, level, "http.request", "route", c.FullPath(), "status", status)
		}()
		c.Next()
	}
}
