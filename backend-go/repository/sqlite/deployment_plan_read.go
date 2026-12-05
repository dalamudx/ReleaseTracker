package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
)

type deploymentPlanRead struct {
	Plan             *deployplan.Plan
	Claim            Claim
	Executor         int64
	Refresh, Deleted bool
	Config           fields
	Material         runtimeconn.Material
	Bindings         []executorBinding
}

func (q *Queue) deploymentPlanRead(ctx context.Context, tx *sql.Tx, token string, id int64, refresh bool) (v deploymentPlanRead, e error) {
	if _, e = (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true); e != nil {
		return
	}
	v.Plan, e = admissionPlan(tx.QueryRowContext(ctx, `SELECT `+admissionColumns+` FROM deployment_plans WHERE task_id=? ORDER BY id DESC LIMIT 1`, id))
	if e != nil {
		return
	}
	if v.Plan == nil {
		return v, taskmgmt.ErrPlanMissing
	}
	var kind, state, payload string
	var pending bool
	if e = tx.QueryRowContext(ctx, `SELECT kind,state,payload,approval_pending FROM tasks WHERE id=?`, id).Scan(&kind, &state, &payload, &pending); e != nil {
		return
	}
	if kind != "deploy" || !pending {
		return
	}
	p, err := materialJSON(&payload)
	if err != nil {
		return v, taskmgmt.ErrPlanEvidence
	}
	n, ok := p["executor_id"].(json.Number)
	if !ok {
		return
	}
	v.Executor, e = n.Int64()
	if e != nil {
		return v, taskmgmt.ErrPlanEvidence
	}
	v.Config, e = modelRow(ctx, tx, `SELECT id,name,runtime_type,runtime_connection_id,tracker_name,tracker_source_id,channel_name,enabled,image_selection_mode,image_reference_mode,update_mode,auto_update_policy,target_ref,maintenance_window,description,health_check FROM executors WHERE id=?`, v.Executor)
	if errors.Is(e, sql.ErrNoRows) {
		if _, e = tx.ExecContext(ctx, `UPDATE tasks SET state='superseded',approval_pending=0,error_code='executor_deleted',message='Executor was deleted',updated_at=? WHERE id=? AND state IN ('queued','retry_wait')`, epoch(q.now()), id); e != nil {
			return
		}
		if _, e = tx.ExecContext(ctx, `UPDATE deployment_plans SET state='superseded' WHERE task_id=?`, id); e != nil {
			return
		}
		v.Deleted = true
		return
	}
	if e != nil {
		return
	}
	v.Refresh = refresh || v.Plan.State == "pending" && v.Plan.ExpiresAt <= epoch(q.now())
	if !v.Refresh {
		return
	}
	if state != "queued" && state != "awaiting_approval" {
		return v, taskmgmt.ErrPlanEvidence
	}
	v.Claim = Claim{ID: id, Payload: json.RawMessage(payload)}
	v.Bindings, e = executorBindings(ctx, tx, v.Executor)
	if e != nil {
		return v, taskmgmt.ErrPlanEvidence
	}
	connection, ok := v.Config["runtime_connection_id"].(int64)
	if !ok {
		return v, taskmgmt.ErrPlanEvidence
	}
	v.Material, e = q.runtimeMaterial(ctx, tx.QueryRowContext, connection)
	if e != nil {
		return v, taskmgmt.ErrPlanEvidence
	}
	return
}

// DeploymentPlan never holds a database transaction over a runtime read.
func (q *Queue) DeploymentPlan(ctx context.Context, token string, id int64, refresh bool, read taskmgmt.PlanEvidenceRead) (*deployplan.Plan, error) {
	var before deploymentPlanRead
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		before, err = q.deploymentPlanRead(ctx, tx, token, id, refresh)
		return err
	})
	if e != nil {
		return nil, e
	}
	if before.Deleted {
		return nil, taskmgmt.ErrExecutorDeleted
	}
	if !before.Refresh {
		return before.Plan, nil
	}
	if read == nil {
		return nil, taskmgmt.ErrPlanEvidence
	}
	evidence, readErr := read(ctx, before.Executor, id)
	var after deploymentPlanRead
	e = q.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		after, err = q.deploymentPlanRead(ctx, tx, token, id, refresh)
		if err != nil || after.Deleted {
			return err
		}
		if readErr != nil || !reflect.DeepEqual(before, after) {
			return taskmgmt.ErrPlanEvidence
		}
		after.Plan, err = stageDeployment(ctx, tx, before.Claim, evidence, epoch(q.now()), true)
		if err != nil {
			return taskmgmt.ErrPlanEvidence
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	if after.Deleted {
		return nil, taskmgmt.ErrExecutorDeleted
	}
	return after.Plan, nil
}
