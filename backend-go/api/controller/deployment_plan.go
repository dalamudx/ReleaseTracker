package controller

import (
	"errors"
	"net/url"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

// RegisterDeploymentPlans is live-admin only; frozen previews never refresh persisted reviews.
func RegisterDeploymentPlans(r gin.IRoutes, store taskmgmt.ReviewPlans, read taskmgmt.PlanEvidenceRead) {
	r.GET("/api/tasks/:id/deployment-plan", func(c *gin.Context) {
		token, ok := sessionToken(c, false)
		if !ok {
			return
		}
		var issues []gin.H
		id := trackerInt(url.Values{"task_id": []string{c.Param("id")}}, "task_id", 0, &issues)
		for _, issue := range issues {
			issue["loc"] = []string{"path", "task_id"}
		}
		refresh := false
		if values := c.Request.URL.Query()["refresh"]; len(values) > 0 {
			value := values[len(values)-1]
			switch strings.ToLower(value) {
			case "true", "t", "1", "yes", "y", "on":
				refresh = true
			case "false", "f", "0", "no", "n", "off":
			default:
				issues = append(issues, gin.H{"loc": []string{"query", "refresh"}, "type": "bool_parsing", "msg": "Input should be a valid boolean, unable to interpret input", "input": value})
			}
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if store == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		plan, e := store.DeploymentPlan(c.Request.Context(), token, int64(id), refresh, read)
		if e != nil {
			deploymentPlanError(c, e)
			return
		}
		c.JSON(200, plan)
	})
}

func deploymentPlanError(c *gin.Context, e error) {
	switch {
	case errors.Is(e, identity.ErrInvalid), errors.Is(e, identity.ErrExpired), errors.Is(e, identity.ErrRevoked), errors.Is(e, identity.ErrReset):
		c.Header("WWW-Authenticate", "Bearer")
		c.JSON(401, gin.H{"detail": e.Error()})
	case errors.Is(e, identity.ErrForbidden):
		c.JSON(403, gin.H{"detail": e.Error()})
	case errors.Is(e, identity.ErrUnavailable):
		c.JSON(503, gin.H{"detail": e.Error()})
	case errors.Is(e, taskmgmt.ErrPlanMissing), errors.Is(e, taskmgmt.ErrMissing):
		c.JSON(404, gin.H{"detail": e.Error()})
	case errors.Is(e, taskmgmt.ErrExecutorDeleted):
		c.JSON(410, gin.H{"detail": e.Error()})
	case errors.Is(e, taskmgmt.ErrPlanEvidence), errors.Is(e, taskmgmt.ErrPlanChanged), errors.Is(e, taskmgmt.ErrApprovalStale), errors.Is(e, taskmgmt.ErrNotAwaitingApproval), errors.Is(e, taskmgmt.ErrTargetOwned), errors.Is(e, taskmgmt.ErrManagedChanged):
		c.JSON(409, gin.H{"detail": e.Error()})
	default:
		c.JSON(500, gin.H{"detail": "Task operation failed"})
	}
}
