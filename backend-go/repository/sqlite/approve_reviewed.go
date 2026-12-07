package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/schedule"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"strconv"
	"time"
)

// Read the current system timezone in the same transaction as the scheduling decision.
func deploymentWindowDelay(ctx context.Context, tx *sql.Tx, executor int64, clock time.Time) (time.Duration, error) {
	var zone string
	var window *string
	if err := tx.QueryRowContext(ctx, `SELECT maintenance_window,coalesce((SELECT value FROM settings WHERE key='system.timezone'),'') FROM executors WHERE id=?`, executor).Scan(&window, &zone); err != nil {
		return 0, err
	}
	var w *struct {
		Start string `json:"start_time"`
		End   string `json:"end_time"`
		Days  []int  `json:"days_of_week"`
	}
	if window != nil && json.Unmarshal([]byte(*window), &w) != nil {
		return 0, errPlanChanged
	}
	var configured *schedule.Window
	if w != nil {
		configured = &schedule.Window{Start: w.Start, End: w.End, Days: w.Days}
	}
	return schedule.UntilWindow(clock, schedule.Settings("", "", zone).Zone, configured), nil
}

// ApproveReviewedDeployment consumes trusted, freshly collected evidence, never request-supplied evidence.
// Legacy Helm identity transitions require separate review handling.
func (q *Queue) ApproveReviewedDeployment(ctx context.Context, token string, id, plan int64, fingerprint string, ev deployplan.Evidence) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		return q.approveReviewedDeployment(ctx, tx, token, id, plan, fingerprint, &ev)
	})
}

// A nil evidence argument is private to the HTTP flow after transactional plan staging.
func (q *Queue) approveReviewedDeployment(ctx context.Context, tx *sql.Tx, token string, id, plan int64, fingerprint string, ev *deployplan.Evidence) error {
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
	clock := q.now()
	now := epoch(clock)
	p, e := materialJSON(&payload)
	if e != nil {
		return e
	}
	if p["executor_id"] != json.Number(strconv.FormatInt(executor, 10)) {
		return errPlanChanged
	}
	s, e := materialJSON(&summary)
	if e != nil || s["helm_identity_review"] != nil && ev != nil {
		return errPlanChanged
	}
	if fingerprint == "" || stored != fingerprint || expires <= now {
		return errPlanChanged
	}
	if ev != nil {
		review, err := deployplan.ReviewTask(id, p, *ev)
		if err != nil || review.Fingerprint != fingerprint || identityKey != review.IdentityKey {
			return errPlanChanged
		}
	}
	if planState == "approved" && (state == "queued" || state == "running") {
		return nil
	}
	if planState != "pending" || state != "queued" || !pending || !approvableReason(reason) {
		return errPlanChanged
	}
	due := now
	if p["manual"] != true && mode == "maintenance_window" {
		delay, err := deploymentWindowDelay(ctx, tx, executor, clock)
		if err != nil {
			return err
		}
		if delay > 0 {
			due = epoch(clock.Add(delay))
			expires = max(expires, due+1800)
		}
	}
	var previous any
	identityReview, hasReview := s["helm_identity_review"].(map[string]any)
	if s["helm_identity_review"] != nil && !hasReview {
		return errPlanChanged
	}
	if hasReview {
		previous = identityReview["previous_identity_key"]
	}
	var conflicts bool
	e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM managed_targets WHERE (executor_id=? OR identity_key=? OR target_id=?) AND (target_id!=? OR executor_id!=? OR (identity_key!=? AND (? IS NULL OR identity_key!=?))))`, executor, identityKey, target, target, executor, identityKey, previous, previous).Scan(&conflicts)
	if e != nil {
		return e
	}
	if conflicts {
		return errors.New("target_already_owned")
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO managed_targets(target_id,executor_id,identity_key,created_at,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(target_id) DO NOTHING`, target, executor, identityKey, now, now); e != nil {
		return e
	}
	if hasReview {
		last, err := strconv.ParseInt(str(identityReview["task_id"]), 10, 64)
		if err != nil || last <= 0 {
			return errPlanChanged
		}
		write := last
		if v := identityReview["last_write_task_id"]; v != nil {
			write, err = strconv.ParseInt(str(v), 10, 64)
			if err != nil || write <= 0 {
				return errPlanChanged
			}
		}
		result, err := tx.ExecContext(ctx, `UPDATE managed_targets SET identity_key=?,updated_at=? WHERE target_id=? AND executor_id=? AND identity_key IN (?,?) AND last_task_id=? AND baseline IS ? AND COALESCE((SELECT MAX(id) FROM tasks WHERE kind='deploy' AND json_extract(payload,'$.executor_id')=? AND json_extract(result,'$.mutation_started')=1),0)=?`, identityKey, now, target, executor, previous, identityKey, last, identityReview["baseline"], executor, write)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("managed_target_changed")
		}
	}
	if _, e = tx.ExecContext(ctx, `UPDATE deployment_plans SET state='approved',approved_at=?,approved_by=?,expires_at=? WHERE id=?`, now, admin.Username, expires, plan); e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, `UPDATE tasks SET approval_pending=0,due_at=?,updated_at=?,error_code=NULL WHERE id=?`, due, now, id)
	return e
}
