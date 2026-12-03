package route

import (
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/gin-gonic/gin"
)

func New(h controller.Health) http.Handler {
	r := gin.New()
	r.GET("/api/health/live", h.Live)
	r.GET("/api/health/ready", h.Ready)
	return r
}
