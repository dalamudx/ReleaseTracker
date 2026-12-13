package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
)

type setupStore interface {
	browserStore
	AdminSetupPending(context.Context) (bool, error)
	CompleteAdminSetup(context.Context, *identity.SetupCode, string, string, *string, *string) (identity.LoginResult, error)
}

// Register after health checks and before all business routes. Each router owns its code.
func RegisterAdminSetup(r *gin.Engine, store setupStore, setup *identity.SetupCode, resume func()) {
	var active atomic.Pointer[identity.SetupCode]
	active.Store(setup)
	finish := func() {
		if active.Swap(nil) != nil {
			resume()
		}
	}
	if setup != nil {
		r.Use(func(c *gin.Context) {
			if active.Load() == nil || c.FullPath() == "" || c.FullPath() == "/" {
				return
			}
			// The local recovery CLI can finish setup outside this process.
			pending, err := store.AdminSetupPending(c.Request.Context())
			if err != nil {
				c.AbortWithStatusJSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
				return
			}
			if !pending {
				finish()
				return
			}
			if c.FullPath() != "/api/auth/setup/status" && c.FullPath() != "/api/auth/setup" {
				c.AbortWithStatusJSON(403, gin.H{"detail": "setup_required"})
			}
		})
	}
	r.GET("/api/auth/setup/status", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		current := active.Load()
		c.JSON(200, gin.H{"required": current != nil, "expired": current != nil && current.Expired()})
	})
	r.POST("/api/auth/setup", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		secure, ok := browserRequest(c, store)
		if !ok {
			return
		}
		var in struct {
			Code     string `json:"setup_code"`
			Password string `json:"password"`
		}
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			c.JSON(422, gin.H{"detail": "invalid_setup_request"})
			return
		}
		agent, peer := requestLoginAudit(c)
		result, err := store.CompleteAdminSetup(c.Request.Context(), active.Load(), in.Code, in.Password, agent, peer)
		switch {
		case err == nil:
			finish()
			writeBrowserSession(c, result, secure)
		case errors.Is(err, identity.ErrSetupComplete):
			c.JSON(409, gin.H{"detail": err.Error()})
		case errors.Is(err, identity.ErrSetupExpired):
			c.JSON(410, gin.H{"detail": err.Error()})
		case errors.Is(err, identity.ErrSetupCode), errors.Is(err, identity.ErrSetupPassword):
			c.JSON(400, gin.H{"detail": err.Error()})
		case errors.Is(err, identity.ErrPasswordTooShort), errors.Is(err, identity.ErrPasswordTooLong):
			c.JSON(422, gin.H{"detail": "invalid_password_length"})
		default:
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
		}
	})
}
