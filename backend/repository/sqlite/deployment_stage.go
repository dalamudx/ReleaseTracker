package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/google/uuid"
)

const admissionColumns = `id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_at,approved_by,applied_at`

func admissionPlan(row *sql.Row) (*deployplan.Plan, error) {
	var p deployplan.Plan
	var raw string
	e := row.Scan(&p.ID, &p.TaskID, &p.ExecutorID, &p.TargetID, &p.Fingerprint, &p.IdentityKey, &p.EvidenceHash, &raw, &p.State, &p.Reason, &p.CreatedAt, &p.ExpiresAt, &p.ApprovedAt, &p.ApprovedBy, &p.AppliedAt)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	p.Summary, e = materialJSON(&raw)
	return &p, e
}

type admissionTarget struct {
	ID, Identity string
	Executor     int64
	Baseline     *string
	LastTask     *int64
}

func managedTargetID(namespace uuid.UUID, executor int64) string {
	return strings.ReplaceAll(uuid.NewSHA1(namespace, []byte(strconv.FormatInt(executor, 10))).String(), "-", "")
}

func loadAdmissionTarget(ctx context.Context, tx *sql.Tx, executor int64) (*admissionTarget, error) {
	var t admissionTarget
	e := tx.QueryRowContext(ctx, `SELECT target_id,executor_id,identity_key,baseline,last_task_id FROM managed_targets WHERE executor_id=?`, executor).Scan(&t.ID, &t.Executor, &t.Identity, &t.Baseline, &t.LastTask)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	return &t, e
}

func approvableReason(reason string) bool {
	return slices.Contains([]string{"unmanaged", "marker_missing", "configuration_drift", "baseline_review_required", "helm_identity_review_required", "version_policy_requires_approval", "version_downgrade_requires_approval", "version_unknown_requires_approval", "manual_update_review"}, reason)
}

// StageDeployment returns no plan when a no-op or closed window has already released the lease.
func (q *Queue) StageDeployment(ctx context.Context, c Claim, ev deployplan.Evidence) (*deployplan.Plan, error) {
	var p *deployplan.Plan
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		p, err = q.stageDeployment(ctx, tx, c, ev, q.now(), false)
		return err
	})
	if e != nil {
		return nil, e
	}
	return p, nil
}

const resumeApprovedTask = `UPDATE tasks SET approval_pending=0,due_at=?,updated_at=?,error_code=CASE WHEN ? THEN 'maintenance_window' END WHERE id=?`

func (q *Queue) stageDeployment(ctx context.Context, tx *sql.Tx, c Claim, ev deployplan.Evidence, clock time.Time, parked bool) (*deployplan.Plan, error) {
	now := epoch(clock)
	var payload, label string
	var attempts, started int
	var pending bool
	query := `SELECT payload,target_label,attempts,approval_pending,coalesce(json_extract(result,'$.mutation_started'),0) FROM tasks WHERE kind='deploy' AND ` + owned
	args := []any{c.ID, c.Owner, now}
	if parked {
		query = `SELECT payload,target_label,attempts,approval_pending,coalesce(json_extract(result,'$.mutation_started'),0) FROM tasks WHERE id=? AND kind='deploy' AND state IN ('queued','awaiting_approval') AND approval_pending=1`
		args = []any{c.ID}
	}
	e := tx.QueryRowContext(ctx, query, args...).Scan(&payload, &label, &attempts, &pending, &started)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, errLeaseLost
	}
	if e != nil {
		return nil, e
	}
	p, e := materialJSON(&payload)
	if e != nil {
		return nil, errPayloadChanged
	}
	raw := string(c.Payload)
	claimed, e := materialJSON(&raw)
	if e != nil || !reflect.DeepEqual(p, claimed) {
		return nil, errPayloadChanged
	}
	if started != 0 {
		return nil, errAlreadyStarted
	}
	if attempts != 0 {
		return nil, errors.New("admission_requires_unstarted_task")
	}
	n, ok := p["executor_id"].(json.Number)
	if !ok {
		return nil, errPayloadChanged
	}
	executor, e := n.Int64()
	if e != nil || executor <= 0 {
		return nil, errPayloadChanged
	}
	if !parked {
		handled, err := q.settleBeforeAdmission(ctx, tx, c, executor, p, ev, clock)
		if handled || err != nil {
			return nil, err
		}
	}
	var installation string
	if e = tx.QueryRowContext(ctx, `SELECT installation_id FROM managed_deployment_identity WHERE singleton=1`).Scan(&installation); e != nil {
		return nil, e
	}
	namespace, e := uuid.Parse(installation)
	if e != nil {
		return nil, errors.New("installation_identity_missing")
	}
	review, e := deployplan.ReviewTask(c.ID, p, ev)
	if e != nil {
		return nil, e
	}
	target, e := loadAdmissionTarget(ctx, tx, executor)
	if e != nil {
		return nil, e
	}
	old, e := admissionPlan(tx.QueryRowContext(ctx, `SELECT `+admissionColumns+` FROM deployment_plans WHERE task_id=? ORDER BY id DESC LIMIT 1`, c.ID))
	if e != nil {
		return nil, e
	}
	identityReview, e := helmAdmissionIdentity(ctx, tx, target, old, ev, installation, review.IdentityKey)
	if e != nil {
		return nil, e
	}
	if len(identityReview) > 0 {
		review.Fingerprint, e = admissionFingerprint(review.Fingerprint, identityReview)
		if e != nil {
			return nil, e
		}
	}
	var occupied int64
	e = tx.QueryRowContext(ctx, `SELECT executor_id FROM managed_targets WHERE identity_key=?`, review.IdentityKey).Scan(&occupied)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	if occupied != 0 && occupied != executor {
		var active bool
		if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM executors WHERE id=?)`, occupied).Scan(&active); e != nil {
			return nil, e
		}
		if !active {
			if _, e = tx.ExecContext(ctx, `DELETE FROM managed_targets WHERE executor_id=?`, occupied); e != nil {
				return nil, e
			}
			occupied = 0
		}
	}
	targetID := managedTargetID(namespace, executor)
	if target != nil {
		targetID = target.ID
	}
	reason, e := deploymentOwnershipReason(ctx, tx, ev, installation, targetID, review.IdentityKey)
	if e != nil {
		return nil, e
	}
	switch {
	case occupied != 0 && occupied != executor:
		reason = "target_already_owned"
	case target != nil && target.Identity != review.IdentityKey:
		reason = "target_identity_changed"
		if len(identityReview) > 0 {
			reason = "helm_identity_review_required"
		}
	case reason != "" && reason != "marker_missing":
	default:
		restored := false
		if target != nil && reason == "" && (target.Baseline == nil || *target.Baseline != review.EvidenceHash) {
			restored, e = restoreAdmissionBaseline(ctx, tx, *target, ev, review, now)
			if e != nil {
				return nil, e
			}
		}
		if !restored {
			if target == nil || target.Baseline == nil {
				reason = "unmanaged"
			} else if reason == "" && *target.Baseline != review.EvidenceHash {
				reason = "configuration_drift"
			}
		}
	}
	if reason == "" {
		var status *string
		e = tx.QueryRowContext(ctx, `SELECT json_extract(result,'$.baseline_status') FROM tasks WHERE kind='deploy' AND id=(`+latestMutation+`)`, executor).Scan(&status)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if status != nil && slices.Contains([]string{"pending", "review_required", "needs_attention"}, *status) {
			reason = "baseline_review_required"
		}
	}
	policy := deployplan.VersionPolicyReason(p, ev)
	if policy != "" && slices.Contains([]string{"", "unmanaged", "configuration_drift"}, reason) {
		reason = policy
	}
	if ev.ConfigurationDiff["truncated"] == true {
		reason = "configuration_diff_incomplete"
	}
	if p["manual"] == true && p["selection_revision"] != json.Number(strconv.Itoa(selectionRulesVersion)) {
		reason = "selection_rules_changed"
	}
	if old != nil && (old.Fingerprint != review.Fingerprint || old.State == "superseded" || old.State == "cancelled" || old.ExpiresAt <= now) {
		old = nil
	}
	if target == nil && old != nil {
		targetID = old.TargetID
		marker, e := deploymentOwnershipReason(ctx, tx, ev, installation, targetID, review.IdentityKey)
		if e != nil {
			return nil, e
		}
		if marker != "" && marker != "marker_missing" {
			reason = marker
		}
	}
	blocked := reason != "" && !approvableReason(reason)
	approved := old != nil && old.State == "approved" && old.ExpiresAt > now && !blocked && (!(policy != "" || reason == "baseline_review_required" || reason == "helm_identity_review_required") || old.ApprovedBy == nil || *old.ApprovedBy != "managed_baseline")
	authorized := reason == "" || approved
	state := "pending"
	if authorized {
		state = "approved"
	} else if blocked {
		state = "blocked"
	}
	if old != nil && old.State == "applied" {
		return nil, errors.New("plan_already_applied")
	}
	oldID := int64(-1)
	if old != nil {
		oldID = old.ID
	}
	if _, e = tx.ExecContext(ctx, `UPDATE deployment_plans SET state='superseded' WHERE task_id=? AND id!=? AND state IN ('pending','approved')`, c.ID, oldID); e != nil {
		return nil, e
	}
	summary, e := deployplan.PublicSummary(label, p, ev)
	if e != nil {
		return nil, e
	}
	if len(identityReview) > 0 {
		summary["helm_identity_review"] = identityReview
	}
	if reason == "configuration_drift" && target != nil && target.LastTask != nil {
		summary["baseline_task_id"] = *target.LastTask
	}
	due := now
	if authorized && pending {
		delay, err := q.deploymentWindowDelay(ctx, tx, c.ID, clock)
		if err != nil {
			return nil, err
		}
		due = epoch(clock.Add(delay))
	}
	expires := due + 1800
	var approvedAt *float64
	var approvedBy *string
	if approved {
		expires = old.ExpiresAt
		approvedAt = old.ApprovedAt
		approvedBy = old.ApprovedBy
	} else if authorized {
		approvedAt = &now
		actor := "managed_baseline"
		approvedBy = &actor
	}
	storedReason := reason
	if storedReason == "" {
		storedReason = "managed"
	}
	data, err := json.Marshal(summary)
	if err != nil {
		return nil, err
	}
	id := oldID
	if old != nil {
		_, e = tx.ExecContext(ctx, `UPDATE deployment_plans SET state=?,reason=?,summary=?,expires_at=?,approved_at=?,approved_by=? WHERE id=?`, state, storedReason, string(data), expires, approvedAt, approvedBy, id)
	} else {
		r, err := tx.ExecContext(ctx, `INSERT INTO deployment_plans(task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_at,approved_by) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, c.ID, executor, targetID, review.Fingerprint, review.IdentityKey, review.EvidenceHash, string(data), state, storedReason, now, expires, approvedAt, approvedBy)
		if err != nil {
			return nil, err
		}
		id, e = r.LastInsertId()
	}
	if e != nil {
		return nil, e
	}
	if !authorized {
		result, e := json.Marshal(fields{"mutation_started": false, "deployment_plan_id": id, "deployment_plan_state": state})
		if e != nil {
			return nil, e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE tasks SET state='queued',approval_pending=1,owner=NULL,lease_until=NULL,updated_at=?,error_code=?,result=? WHERE id=?`, now, reason, string(result), c.ID); e != nil {
			return nil, e
		}
		event := "executor_approval_required"
		if blocked {
			event = "executor_deployment_blocked"
		}
		data, e := json.Marshal(fields{"task_id": c.ID, "executor_id": executor, "executor_name": label, "reason": reason, "plan_id": id})
		if e != nil {
			return nil, e
		}
		if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO deployment_admission_events(plan_id,event,payload,created_at,due_at) VALUES(?,?,?,?,?)`, id, event, string(data), now, now); e != nil {
			return nil, e
		}
	} else if pending {
		if _, e = tx.ExecContext(ctx, resumeApprovedTask, due, now, due > now, c.ID); e != nil {
			return nil, e
		}
	}
	return admissionPlan(tx.QueryRowContext(ctx, `SELECT `+admissionColumns+` FROM deployment_plans WHERE id=?`, id))
}
