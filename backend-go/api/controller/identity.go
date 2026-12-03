package controller

import (
	"net/http"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

// ReadAccess is only for read routes. Cookie-authorized writes require separate CSRF validation.
func ReadAccess(a identity.Access, admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.AbortWithStatus(http.StatusMethodNotAllowed)
			return
		}
		raw := c.GetHeader("Authorization")
		scheme, token, _ := strings.Cut(raw, " ")
		bearer := strings.EqualFold(scheme, "Bearer")
		if !bearer {
			token = ""
			for _, name := range []string{"__Host-releasetracker-access", "releasetracker-access"} {
				if cookie, err := c.Request.Cookie(name); err == nil && cookie.Value != "" {
					token = cookie.Value
					break
				}
			}
		}
		if token == "" && !bearer {
			c.Header("WWW-Authenticate", "Bearer")
			c.AbortWithStatusJSON(401, gin.H{"detail": "Not authenticated"})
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

func Me(c *gin.Context) { c.JSON(http.StatusOK, c.MustGet("current_user")) }
