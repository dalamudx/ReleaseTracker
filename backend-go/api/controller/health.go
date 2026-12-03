package controller

import (
	"context"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/instance"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/instance"
	"github.com/gin-gonic/gin"
)

type Health struct{ Check func(context.Context) error }

func (Health) Live(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": instance.OK}) }
func (h Health) Ready(c *gin.Context) {
	status := uc.Readiness(c.Request.Context(), h.Check)
	code := http.StatusOK
	if status != instance.OK {
		code = http.StatusServiceUnavailable
	}
	c.JSON(code, gin.H{"status": status})
}
