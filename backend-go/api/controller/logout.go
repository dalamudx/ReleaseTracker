package controller

import (
	"context"

	"github.com/gin-gonic/gin"
)

// RegisterLogout mounts the API logout only on a writable store, not the frozen preview.
func RegisterLogout(r gin.IRoutes, store interface {
	Logout(context.Context, string) error
}) {
	r.POST("/api/auth/logout", func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		if store == nil || store.Logout(c.Request.Context(), token) != nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		c.JSON(200, gin.H{"message": "Logged out successfully"})
	})
}
