package route

import (
	"log/slog"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/middleware"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/tasklist"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

func New(h controller.Health, access identity.Access, tasks tasklist.Reader, logger *slog.Logger) http.Handler {
	r := gin.New()
	r.Use(middleware.Requests(logger))
	r.GET("/api/health/live", h.Live)
	r.GET("/api/health/ready", h.Ready)
	r.GET("/api/auth/me", controller.ReadAccess(access, false), controller.Me)
	r.GET("/api/tasks", controller.ReadAccess(access, true), controller.TaskList(tasks))
	return r
}
