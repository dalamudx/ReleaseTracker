package taskmgmt

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

var ErrPlanMissing = errors.New("Deployment plan not found")
var ErrExecutorDeleted = errors.New("Executor was deleted; task has been superseded")
var ErrPlanEvidence = errors.New("deployment_evidence_unavailable")
var ErrApprovalStale = errors.New("approval_stale_or_blocked")
var ErrNotAwaitingApproval = errors.New("task_not_awaiting_approval")
var ErrPlanChanged = errors.New("deployment_plan_changed")
var ErrTargetOwned = errors.New("target_already_owned")
var ErrManagedChanged = errors.New("managed_target_changed")

// PlanEvidenceRead collects server-bound evidence and checks configuration/bindings across the read.
// It receives only persisted IDs, never request-supplied targets or evidence.
type PlanEvidenceRead func(context.Context, int64, int64) (deployplan.Evidence, error)

type ReviewPlans interface {
	DeploymentPlan(context.Context, string, int64, bool, PlanEvidenceRead) (*deployplan.Plan, error)
}

type PlanApproval struct {
	PlanID      int64  `json:"plan_id"`
	Fingerprint string `json:"fingerprint"`
}

type ApprovalReceipt struct {
	TaskID int64  `json:"task_id"`
	PlanID int64  `json:"plan_id"`
	Status string `json:"status"`
}

type PlanApprover interface {
	ApproveDeploymentPlan(context.Context, string, int64, PlanApproval, PlanEvidenceRead) (ApprovalReceipt, error)
}
