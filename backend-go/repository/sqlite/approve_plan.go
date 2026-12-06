package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
)

func (q *Queue) supersedeDeletedExecutor(ctx context.Context, tx *sql.Tx, id int64) error {
	if _, e := tx.ExecContext(ctx, `UPDATE tasks SET state='superseded',approval_pending=0,error_code='executor_deleted',message='Executor was deleted',updated_at=? WHERE id=? AND state IN ('queued','retry_wait')`, epoch(q.now()), id); e != nil {
		return e
	}
	_, e := tx.ExecContext(ctx, `UPDATE deployment_plans SET state='superseded' WHERE task_id=?`, id)
	return e
}

func (q *Queue) approvalPlanRead(ctx context.Context, tx *sql.Tx, token string, id int64, in taskmgmt.PlanApproval) (deploymentPlanRead, error) {
	var v deploymentPlanRead
	if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true); e != nil {
		return v, e
	}
	var missing bool
	e := tx.QueryRowContext(ctx, `SELECT json_extract(payload,'$.executor_id') IS NOT NULL AND NOT EXISTS(SELECT 1 FROM executors WHERE id=json_extract(tasks.payload,'$.executor_id')) FROM tasks WHERE id=?`, id).Scan(&missing)
	if errors.Is(e, sql.ErrNoRows) {
		return v, taskmgmt.ErrMissing
	}
	if e != nil {
		return v, e
	}
	if missing {
		v.Deleted = true
		return v, q.supersedeDeletedExecutor(ctx, tx, id)
	}
	v, e = q.deploymentPlanRead(ctx, tx, token, id, false)
	if errors.Is(e, taskmgmt.ErrPlanMissing) {
		return v, taskmgmt.ErrApprovalStale
	}
	if e != nil || v.Deleted {
		return v, e
	}
	if v.Pending && v.Plan.Summary["configuration_diff"] != nil {
		if v.Plan.ID != in.PlanID || v.Plan.Fingerprint != in.Fingerprint {
			return v, taskmgmt.ErrPlanChanged
		}
		return q.deploymentPlanRead(ctx, tx, token, id, true)
	}
	return v, nil
}

func (q *Queue) approveStoredPlan(ctx context.Context, tx *sql.Tx, token string, id int64, in taskmgmt.PlanApproval, v deploymentPlanRead) error {
	p := v.Plan
	if p.ID != in.PlanID || p.Fingerprint != in.Fingerprint || p.ExpiresAt <= epoch(q.now()) {
		return taskmgmt.ErrApprovalStale
	}
	if !(p.State == "approved" && (v.State == "queued" || v.State == "running")) {
		if !approvableReason(p.Reason) {
			return taskmgmt.ErrApprovalStale
		}
		if p.State != "pending" || v.State != "queued" || !v.Pending {
			return taskmgmt.ErrNotAwaitingApproval
		}
	}
	e := q.approveReviewedDeployment(ctx, tx, token, id, p.ID, in.Fingerprint, nil)
	if errors.Is(e, errPlanChanged) {
		return taskmgmt.ErrApprovalStale
	}
	if e != nil {
		switch e.Error() {
		case "target_already_owned":
			return taskmgmt.ErrTargetOwned
		case "managed_target_changed":
			return taskmgmt.ErrManagedChanged
		}
	}
	return e
}

// ApproveDeploymentPlan only authorizes the reviewed plan; the worker still rechecks before any write.
func (q *Queue) ApproveDeploymentPlan(ctx context.Context, token string, id int64, in taskmgmt.PlanApproval, read taskmgmt.PlanEvidenceRead) (out taskmgmt.ApprovalReceipt, e error) {
	var before deploymentPlanRead
	e = q.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		before, err = q.approvalPlanRead(ctx, tx, token, id, in)
		if err != nil || before.Deleted {
			return err
		}
		if !before.Refresh {
			return q.approveStoredPlan(ctx, tx, token, id, in, before)
		}
		return nil
	})
	if e != nil {
		return
	}
	if before.Deleted {
		return out, taskmgmt.ErrExecutorDeleted
	}
	out = taskmgmt.ApprovalReceipt{TaskID: id, PlanID: before.Plan.ID, Status: "queued"}
	if !before.Refresh {
		return
	}
	if read == nil {
		return taskmgmt.ApprovalReceipt{}, taskmgmt.ErrPlanEvidence
	}
	ev, readErr := read(ctx, before.Executor, id)
	var changed, deleted bool
	e = q.transaction(ctx, func(tx *sql.Tx) error {
		after, err := q.approvalPlanRead(ctx, tx, token, id, in)
		if err != nil {
			return err
		}
		if after.Deleted {
			deleted = true
			return nil
		}
		if readErr != nil || !reflect.DeepEqual(before, after) {
			return taskmgmt.ErrPlanEvidence
		}
		after.Plan, err = stageDeployment(ctx, tx, before.Claim, ev, epoch(q.now()), true)
		if err != nil {
			return taskmgmt.ErrPlanEvidence
		}
		if after.Plan.Fingerprint != in.Fingerprint || (after.Plan.State != "pending" && after.Plan.State != "approved") {
			changed = true
			return nil
		}
		in.PlanID = after.Plan.ID
		out.PlanID = in.PlanID
		return q.approveStoredPlan(ctx, tx, token, id, in, after)
	})
	if deleted {
		e = taskmgmt.ErrExecutorDeleted
	} else if changed {
		e = taskmgmt.ErrPlanChanged
	}
	if e != nil {
		out = taskmgmt.ApprovalReceipt{}
	}
	return
}
