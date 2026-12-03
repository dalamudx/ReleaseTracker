package route

import (
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

func New(h controller.Health, access identity.Access) http.Handler {
	r := gin.New()
	r.GET("/api/health/live", h.Live)
	r.GET("/api/health/ready", h.Ready)
	r.GET("/api/auth/me", controller.ReadAccess(access, false), controller.Me)
	return r
}
