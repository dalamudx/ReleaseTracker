package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/credentials"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

type securityKeysStore interface {
	SecurityKeysStatus(context.Context) (credentials.SecurityKeysStatus, error)
	RotateJWTSecret(context.Context, *string, bool) (credentials.JwtRotationResult, error)
	RotateEncryptionKey(context.Context, *string, bool) (credentials.EncryptionRotationResult, error)
}

func RegisterSecurityKeys(r gin.IRoutes, store securityKeysStore, access identity.Access) {
	r.GET("/api/settings/security-keys", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		st, err := store.SecurityKeysStatus(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, st)
	})

	decodeRot := func(c *gin.Context) (*string, bool, bool) {
		var in struct {
			Value    *string `json:"value"`
			Generate bool    `json:"generate"`
		}
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
		err := d.Decode(&in)
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
			return nil, false, false
		}
		if err != nil || d.Decode(new(any)) != io.EOF {
			c.JSON(422, gin.H{"detail": "Invalid rotation request"})
			return nil, false, false
		}
		return in.Value, in.Generate, true
	}

	r.POST("/api/settings/security-keys/jwt-secret", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		val, gen, ok := decodeRot(c)
		if !ok {
			return
		}
		res, err := store.RotateJWTSecret(c.Request.Context(), val, gen)
		if err != nil {
			if errors.Is(err, credentials.ErrKeyRotationInput) {
				c.JSON(400, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, res)
	})

	r.POST("/api/settings/security-keys/encryption-key", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		val, gen, ok := decodeRot(c)
		if !ok {
			return
		}
		res, err := store.RotateEncryptionKey(c.Request.Context(), val, gen)
		if err != nil {
			if errors.Is(err, credentials.ErrKeyRotationInput) {
				c.JSON(400, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, res)
	})
}
