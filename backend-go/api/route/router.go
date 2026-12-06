package route

import (
	"log/slog"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/middleware"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/currentview"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/tasklist"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/trackermgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

func New(h controller.Health, access identity.Access, tasks tasklist.Reader, current currentview.Reader, trackers trackermgmt.Reader, executors executormgmt.Reader, logger *slog.Logger) http.Handler {
	r := gin.New()
	r.Use(middleware.Requests(logger))
	r.GET("/api/health/live", h.Live)
	r.GET("/api/health/ready", h.Ready)
	r.GET("/api/auth/me", controller.ReadAccess(access, false), controller.Me)
	r.GET("/api/tasks", controller.ReadAccess(access, true), controller.TaskList(tasks))
	r.GET("/api/tasks/:id", controller.ReadAccess(access, true), controller.TaskDetail(tasks))
	r.GET("/api/executors", controller.ReadAccess(access, true), controller.ExecutorList(executors))
	r.GET("/api/executors/:executor_id", controller.ReadAccess(access, true), controller.ExecutorDetail(executors))
	r.GET("/api/executors/:executor_id/history", controller.ReadAccess(access, true), controller.ExecutorHistory(executors))
	r.POST("/api/trackers/version-preview", controller.PreviewAccess(access), controller.VersionPreview)
	manage := controller.TrackerManagement(trackers)
	admin := controller.ReadAccess(access, true)
	r.GET("/api/trackers", admin, manage)
	r.GET("/api/trackers/:tracker_name", admin, manage)
	r.GET("/api/trackers/:tracker_name/config", admin, manage)
	r.GET("/api/trackers/:tracker_name/releases/history", admin, controller.TrackerHistory(trackers))
	r.GET("/api/trackers/:tracker_name/selection-diagnostics", admin, controller.TrackerDiagnostics(trackers))
	r.GET("/api/trackers/:tracker_name/current", controller.ReadAccess(access, true), controller.CurrentView(current))
	r.GET("/api/releases/latest", controller.ReadAccess(access, true), controller.LatestCurrent(current))
	return r
}
