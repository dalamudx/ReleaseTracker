package controller

import (
	"net/http"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

// ReadAccess is only for read routes. Cookie-authorized writes require separate CSRF validation.
func ReadAccess(a identity.Access, admin bool) gin.HandlerFunc { return sessionAccess(a, admin, false) }

// PreviewAccess authorizes only the side-effect-free version preview POST, not configuration writes.
func PreviewAccess(a identity.Access) gin.HandlerFunc { return sessionAccess(a, true, true) }
func sessionAccess(a identity.Access, admin, preview bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if (!preview && c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) || (preview && c.Request.Method != http.MethodPost) {
			c.AbortWithStatus(http.StatusMethodNotAllowed)
			return
		}
		token, ok := sessionToken(c, preview)
		if !ok {
			return
		}
		u, err := a.Read(c.Request.Context(), token, admin)
		if err != nil {
			code := http.StatusUnauthorized
			switch err {
			case identity.ErrForbidden:
				code = http.StatusForbidden
			case identity.ErrUnavailable:
				code = http.StatusServiceUnavailable
			default:
				c.Header("WWW-Authenticate", "Bearer")
			}
			c.AbortWithStatusJSON(code, gin.H{"detail": err.Error()})
			return
		}
		c.Set("current_user", u)
		c.Next()
	}
}

// Explicit bearer authentication never falls back to a browser cookie.
func sessionToken(c *gin.Context, unsafe bool) (string, bool) {
	raw := c.GetHeader("Authorization")
	scheme, token, _ := strings.Cut(raw, " ")
	bearer := strings.EqualFold(scheme, "Bearer")
	if !bearer {
		token = sessionCookie(c.Request, "access")
		if token != "" && unsafe && !validCSRF(c.Request) {
			c.AbortWithStatusJSON(403, gin.H{"detail": "CSRF validation failed"})
			return "", false
		}
	}
	if token == "" && !bearer {
		c.Header("WWW-Authenticate", "Bearer")
		c.AbortWithStatusJSON(401, gin.H{"detail": "Not authenticated"})
		return "", false
	}
	return token, true
}
func Me(c *gin.Context) { c.JSON(http.StatusOK, c.MustGet("current_user")) }
