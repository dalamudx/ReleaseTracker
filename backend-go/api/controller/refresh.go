package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

func refreshTokenBody(c *gin.Context) (string, bool) {
	var token string
	var fields map[string]json.RawMessage
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
	err := d.Decode(&fields)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		c.JSON(413, gin.H{"detail": "Request body too large"})
		return "", false
	}
	if err != nil || d.Decode(new(any)) != io.EOF || len(fields) != 1 || json.Unmarshal(fields["refresh_token"], &token) != nil || token == "" {
		c.JSON(422, gin.H{"detail": "Invalid refresh request"})
		return "", false
	}
	return token, true
}

type refreshStore interface {
	Refresh(context.Context, string) (identity.TokenPair, error)
}

func refreshPair(c *gin.Context, store refreshStore, token string) (identity.TokenPair, bool) {
	if store != nil {
		pair, err := store.Refresh(c.Request.Context(), token)
		switch {
		case err == nil:
			return pair, true
		case errors.Is(err, identity.ErrReset), errors.Is(err, identity.ErrRefresh), errors.Is(err, identity.ErrTokenType):
			c.JSON(401, gin.H{"detail": err.Error()})
			return identity.TokenPair{}, false
		}
	}
	c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
	return identity.TokenPair{}, false
}

// RegisterRefresh accepts only a JSON refresh token; it never reads credentials from the URL or cookies.
func RegisterRefresh(r gin.IRoutes, store refreshStore) {
	r.POST("/api/auth/refresh", func(c *gin.Context) {
		if c.Request.URL.Query().Has("refresh_token") {
			c.JSON(400, gin.H{"detail": "Refresh tokens are not accepted in query strings"})
			return
		}
		token, ok := refreshTokenBody(c)
		if !ok {
			return
		}
		if pair, ok := refreshPair(c, store, token); ok {
			c.Header("Cache-Control", "no-store")
			c.JSON(200, pair)
		}
	})
}
