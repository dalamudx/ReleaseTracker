package taskmgmt

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

var ErrPlanMissing = errors.New("Deployment plan not found")
var ErrExecutorDeleted = errors.New("Executor was deleted; task has been superseded")
var ErrPlanEvidence = errors.New("deployment_evidence_unavailable")

// PlanEvidenceRead collects server-bound evidence and checks configuration/bindings across the read.
// It receives only persisted IDs, never request-supplied targets or evidence.
type PlanEvidenceRead func(context.Context, int64, int64) (deployplan.Evidence, error)

type ReviewPlans interface {
	DeploymentPlan(context.Context, string, int64, bool, PlanEvidenceRead) (*deployplan.Plan, error)
}
