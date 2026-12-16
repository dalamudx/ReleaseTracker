package controller

import (
	"context"
	"errors"
	domain "github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
)

type ProbeStore interface {
	ProbeMaterial(context.Context, string, string, []byte) (domain.Material, error)
}

func probeBody(c *gin.Context) ([]byte, bool) {
	raw, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if e != nil {
		var large *http.MaxBytesError
		if errors.As(e, &large) {
			c.JSON(413, gin.H{"detail": "Deployment environment configuration is too large"})
		} else {
			c.JSON(400, gin.H{"detail": "Invalid request body"})
		}
		return nil, false
	}
	return raw, true
}
func probeError(c *gin.Context, e error) {
	code := 500
	detail := "Deployment environment lookup failed"
	switch e {
	case identity.ErrInvalid, identity.ErrExpired, identity.ErrReset, identity.ErrRevoked:
		code = 401
		c.Header("WWW-Authenticate", "Bearer")
	case identity.ErrForbidden:
		code = 403
	case identity.ErrUnavailable:
		code = 503
	case domain.ErrDiscoverRequest:
		code = 422
	case domain.ErrDiscoverFailed, domain.ErrSSHRequired:
		code = 400
	case domain.ErrConnectionMissing:
		code = 404
	case domain.ErrCredentialType, domain.ErrMissingCredential, domain.ErrMaterial, domain.ErrDisabled:
		code = 400
	}
	if code != 500 {
		detail = e.Error()
	}
	c.JSON(code, gin.H{"detail": detail})
}

func probeUnchanged(c *gin.Context, id int64, before [32]byte, current domain.Material) bool {
	after, e := current.Fingerprint()
	if e != nil {
		probeError(c, e)
		return false
	}
	if current.ID != id || before != after {
		c.JSON(http.StatusConflict, gin.H{"detail": "Deployment environment changed during discovery. Refresh and retry."})
		return false
	}
	return true
}

// RegisterRuntimeDiscovery is opt-in: frozen preview credentials must not authorize outbound reads.
func RegisterRuntimeDiscovery(r gin.IRoutes, s ProbeStore, probe func(context.Context, domain.Material) (any, error)) {
	register := func(path, kind string) {
		r.POST(path, func(c *gin.Context) {
			token, ok := sessionToken(c, true)
			if !ok {
				return
			}
			raw, ok := probeBody(c)
			if !ok {
				return
			}
			ctx := c.Request.Context()
			m, e := s.ProbeMaterial(ctx, token, kind, raw)
			if e != nil {
				probeError(c, e)
				return
			}
			before, e := m.Fingerprint()
			if e != nil {
				probeError(c, e)
				return
			}
			items, e := probe(ctx, m)
			if e != nil {
				detail := "Endpoint discovery failed"
				if kind == "kubernetes" {
					detail = "Namespace discovery failed"
				}
				c.JSON(400, gin.H{"detail": detail})
				return
			}
			// A slow discovery must not release inventory after revocation or credential rotation.
			current, e := s.ProbeMaterial(ctx, token, kind, raw)
			if e != nil {
				probeError(c, e)
				return
			}
			if !probeUnchanged(c, m.ID, before, current) {
				return
			}
			c.JSON(200, gin.H{"items": items})
		})
	}
	register("/api/deployment-environments/discover-kubernetes-namespaces", "kubernetes")
	register("/api/deployment-environments/discover-portainer-endpoints", "portainer")
}
