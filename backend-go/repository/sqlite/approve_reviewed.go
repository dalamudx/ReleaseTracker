package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"slices"
	"strconv"
)

// ApproveReviewedDeployment consumes trusted, freshly collected evidence, never request-supplied evidence. The original task is released only after the current administrator, plan and ownership agree. Maintenance-window scheduling and legacy Helm identity transitions require separate handling.
func (q *Queue) ApproveReviewedDeployment(ctx context.Context, token string, id, plan int64, fingerprint string, ev deployplan.Evidence) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		admin, e := (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true)
		if e != nil {
			return e
		}
		var payload, state, planState, reason, target, identityKey, stored, summary, mode string
		var executor int64
		var pending bool
		var expires float64
		e = tx.QueryRowContext(ctx, `SELECT t.payload,t.state,t.approval_pending,p.executor_id,p.target_id,p.identity_key,p.fingerprint,p.state,p.reason,p.summary,p.expires_at,e.update_mode FROM tasks t JOIN deployment_plans p ON p.task_id=t.id JOIN executors e ON e.id=p.executor_id WHERE t.id=? AND t.kind='deploy' AND p.id=? AND e.enabled AND p.id=(SELECT max(id) FROM deployment_plans WHERE task_id=t.id)`, id, plan).Scan(&payload, &state, &pending, &executor, &target, &identityKey, &stored, &planState, &reason, &summary, &expires, &mode)
		if errors.Is(e, sql.ErrNoRows) {
			return errPlanChanged
		}
		if e != nil {
			return e
		}
		now := epoch(q.now())
		p, e := materialJSON(&payload)
		if e != nil {
			return e
		}
		if p["executor_id"] != json.Number(strconv.FormatInt(executor, 10)) || p["manual"] != true && mode == "maintenance_window" {
			return errPlanChanged
		}
		s, e := materialJSON(&summary)
		if e != nil || s["helm_identity_review"] != nil {
			return errPlanChanged
		}
		review, e := deployplan.ReviewTask(id, p, ev)
		if e != nil || fingerprint == "" || stored != fingerprint || review.Fingerprint != fingerprint || identityKey != review.IdentityKey || expires <= now {
			return errPlanChanged
		}
		if planState == "approved" && (state == "queued" || state == "running") {
			return nil
		}
		if planState != "pending" || state != "queued" || !pending || !slices.Contains([]string{"unmanaged", "marker_missing", "configuration_drift", "baseline_review_required", "version_policy_requires_approval", "version_downgrade_requires_approval", "version_unknown_requires_approval", "manual_update_review"}, reason) {
			return errPlanChanged
		}
		var conflicts bool
		e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM managed_targets WHERE (executor_id=? OR identity_key=? OR target_id=?) AND (target_id!=? OR executor_id!=? OR identity_key!=?))`, executor, identityKey, target, target, executor, identityKey).Scan(&conflicts)
		if e != nil {
			return e
		}
		if conflicts {
			return errors.New("target_already_owned")
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO managed_targets(target_id,executor_id,identity_key,created_at,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(target_id) DO NOTHING`, target, executor, identityKey, now, now); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE deployment_plans SET state='approved',approved_at=?,approved_by=? WHERE id=?`, now, admin.Username, plan); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `UPDATE tasks SET approval_pending=0,due_at=?,updated_at=?,error_code=NULL WHERE id=?`, now, now, id)
		return e
	})
}
