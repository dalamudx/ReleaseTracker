package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
)

// Only inspection may resolve a completed deployment's frozen coordinates.
func evidenceRequest(ctx context.Context, tx *sql.Tx, executor, task int64, inspection bool) (payload, scope string, baseline bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT payload,resource_key,state IN ('succeeded','skipped') FROM tasks
		WHERE id=? AND kind='deploy' AND json_extract(payload,'$.executor_id')=? AND
		(state IN ('queued','retry_wait','running','awaiting_approval') OR
		 (? AND state IN ('succeeded','skipped') AND json_extract(result,'$.mutation_started')=1
		 AND json_extract(result,'$.baseline_status')='pending'))`, task, executor, inspection).Scan(&payload, &scope, &baseline)
	return
}

// RefreshBaseline reads the runtime outside SQLite. Never rewrite a successful deployment on inspection failure.
func (q *Queue) RefreshBaseline(ctx context.Context, read taskmgmt.PlanEvidenceRead) (bool, error) {
	var id, executor int64
	var payload, result string
	const pending = `kind='deploy' AND state IN ('succeeded','skipped') AND json_extract(result,'$.baseline_status')='pending'`
	err := q.db.QueryRowContext(ctx, `SELECT id,json_extract(payload,'$.executor_id'),payload,result FROM tasks WHERE `+pending+`
		AND coalesce(json_extract(result,'$.baseline_next_attempt'),0)<=? ORDER BY id LIMIT 1`, epoch(q.now())).Scan(&id, &executor, &payload, &result)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	probe, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ev, readErr := read(probe, executor, id)
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		var attempts int
		err := tx.QueryRowContext(ctx, `SELECT coalesce(json_extract(result,'$.baseline_attempts'),0) FROM tasks WHERE id=? AND payload=? AND result=? AND `+pending, id, payload, result).Scan(&attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		now := epoch(q.now())
		status, reason, err := applyBaseline(ctx, tx, executor, id, payload, ev, readErr, now)
		if err != nil {
			return err
		}
		var due *float64
		if status == "pending" {
			attempts++
			if attempts >= evidencePatience {
				status, reason = "review_required", "evidence_exhausted"
			} else {
				delay := 30 << min(attempts/5, 3)
				next := now + float64(delay)
				due = &next
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.baseline_status',?,'$.baseline_reason',nullif(?,''),
			'$.baseline_attempts',?,'$.baseline_next_attempt',?),updated_at=? WHERE id=?`, status, reason, attempts, due, now, id)
		return err
	})
	return err == nil, err
}

// Deployment and recovery attempts serialize under the same executor fence. Only
// attempts that crossed the write checkpoint count; old receipts may lack an attempt.
const latestMutation = `SELECT m.id FROM tasks m WHERE m.kind IN ('deploy','recover')
	AND json_extract(m.payload,'$.executor_id')=? AND json_extract(m.result,'$.mutation_started')=1
	ORDER BY (SELECT max(a.id) FROM task_attempts a WHERE a.task_id=m.id) DESC,m.id DESC LIMIT 1`

func applyBaseline(ctx context.Context, tx *sql.Tx, executor, id int64, payload string, ev deployplan.Evidence, readErr error, now float64) (string, string, error) {
	plan, err := admissionPlan(tx.QueryRowContext(ctx, `SELECT `+admissionColumns+` FROM deployment_plans WHERE task_id=? AND executor_id=? ORDER BY id DESC LIMIT 1`, id, executor))
	if err != nil {
		return "", "", err
	}
	if plan == nil {
		return "review_required", "plan_missing", nil
	}
	target, err := loadAdmissionTarget(ctx, tx, executor)
	if err != nil {
		return "", "", err
	}
	var latest int64
	err = tx.QueryRowContext(ctx, `SELECT coalesce((`+latestMutation+`),0)`, executor).Scan(&latest)
	if err != nil {
		return "", "", err
	}
	if latest != 0 && latest != id || plan.State == "superseded" || plan.State == "cancelled" {
		return "superseded", "newer_deployment", nil
	}
	if plan.State != "approved" && plan.State != "applied" || plan.ApprovedAt == nil || latest != id {
		return "review_required", "deployment_receipt_missing", nil
	}
	if target == nil || target.ID != plan.TargetID || target.Identity != plan.IdentityKey {
		return "review_required", "target_identity_changed", nil
	}
	p, err := materialJSON(&payload)
	if err != nil {
		return "", "", err
	}
	// The executor can change between the last remote read and this transaction.
	snapshot, err := readExecutorSnapshot(ctx, tx, executor, true, true)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errSnapshotUnsupported) {
		return "review_required", "target_unavailable", nil
	}
	if err != nil {
		return "", "", err
	}
	if snapshot.Identity != p["config_identity"] || errors.Is(readErr, errPayloadChanged) {
		return "review_required", "configuration_changed", nil
	}
	if readErr != nil {
		return "pending", "evidence_unavailable", nil
	}
	review, err := deployplan.ReviewTask(id, p, ev)
	if err != nil || review.IdentityKey != plan.IdentityKey {
		return "review_required", "target_identity_changed", nil
	}
	owned := target.LastTask != nil && *target.LastTask == id
	if expected := str(plan.Summary["desired_configuration_hash"]); expected != "" {
		if ev.ConfigurationHash == nil || *ev.ConfigurationHash != expected {
			return "review_required", "configuration_changed", nil
		}
	} else if !owned || target.Baseline == nil || ev.PreRolloutHash == nil || *ev.PreRolloutHash != *target.Baseline {
		return "review_required", "legacy_plan_missing_proof", nil
	}
	if !deployplan.TargetsVerified(p, ev) {
		return "pending", "artifact_unverified", nil
	}
	if !sameDeploymentMarkers(ev, id) || plan.State == "applied" && !owned {
		return "review_required", "deployment_marker_changed", nil
	}
	var installation string
	if err := tx.QueryRowContext(ctx, `SELECT installation_id FROM managed_deployment_identity WHERE singleton=1`).Scan(&installation); err != nil {
		return "", "", err
	}
	if reason, err := deploymentOwnershipReason(ctx, tx, ev, installation, target.ID, review.IdentityKey); err != nil || reason != "" {
		return "review_required", reason, err
	}
	r, err := tx.ExecContext(ctx, `UPDATE managed_targets SET baseline=?,last_task_id=?,updated_at=? WHERE target_id=? AND executor_id=? AND identity_key=? AND last_task_id IS ?`, review.EvidenceHash, id, now, target.ID, executor, review.IdentityKey, target.LastTask)
	if err != nil {
		return "", "", err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return "review_required", "target_identity_changed", err
	}
	_, err = tx.ExecContext(ctx, `UPDATE deployment_plans SET state='applied',applied_at=coalesce(applied_at,?) WHERE id=?`, now, plan.ID)
	return "verified", "", err
}
