package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"
)

// Private products of configuration normalization and runtime identity resolution, never HTTP input.
type deploymentSnapshot struct {
	Identity, ResourceKey string
	Health                fields
	Executor              fields
	Connection            fields
}

var configDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
var provenResource = regexp.MustCompile(`^deployment-mutations:(engine|cluster):[0-9a-f]{64}$`)

// The caller owns an immediate transaction through snapshot construction and enqueue. No runtime I/O here.
func enqueueDesired(ctx context.Context, tx *sql.Tx, executor int64, revision string, s deploymentSnapshot, now time.Time) (int64, error) {
	if !configDigest.MatchString(s.Identity) || s.Health == nil || (s.ResourceKey != "deployment-mutations" && !provenResource.MatchString(s.ResourceKey)) {
		return 0, errors.New("invalid_deployment_snapshot")
	}
	v, e := automaticTargets(ctx, tx, executor, revision)
	if e != nil {
		return 0, e
	}
	base := fmt.Sprintf("desired:%d:%s:%s", executor, revision, s.Identity)
	if v.after > 0 {
		base += fmt.Sprintf(":after:%d", v.after)
	}
	if v.backfill {
		var stored string
		if e = tx.QueryRowContext(ctx, `SELECT json_set(desired_target,'$.desired_after_task_id',?) FROM executor_desired_state WHERE executor_id=?`, v.after, executor).Scan(&stored); e != nil {
			return 0, e
		}
		raw, e := desiredJSON(json.RawMessage(stored))
		if e != nil {
			return 0, e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE executor_desired_state SET desired_target=?,desired_target_fingerprint=? WHERE executor_id=?`, raw, raw, executor); e != nil {
			return 0, e
		}
	}
	key := base
	// Match literal keys: tracker names may include SQL LIKE wildcards.
	var failures int
	var last float64
	e = tx.QueryRowContext(ctx, `SELECT count(DISTINCT t.id),coalesce(max(t.updated_at),0) FROM task_triggers g JOIN tasks t ON t.id=g.task_id WHERE g.trigger_key IN (?,?,?) AND t.kind='deploy' AND t.state='failed' AND (json_type(t.result,'$.mutation_started')='false' OR (json_type(t.result,'$.mutation_started') IS NULL AND t.attempts=0))`, base, base+":retry1", base+":retry2").Scan(&failures, &last)
	if e != nil {
		return 0, e
	}
	if failures > 2 {
		return 0, errDesiredRetryLimit
	}
	if failures > 0 {
		key = fmt.Sprintf("%s:retry%d", base, failures)
		earliest := last + float64(300*failures)
		if epoch(now) < earliest {
			sec, frac := math.Modf(earliest)
			return 0, &desiredRetryDue{time.Unix(int64(sec), int64(math.Round(frac*1e6))*1000)}
		}
	}
	var health any = s.Health
	var frozen string
	e = tx.QueryRowContext(ctx, `SELECT json_extract(t.payload,'$.health_check') FROM tasks t JOIN task_triggers g ON g.task_id=t.id WHERE g.trigger_key=? AND t.kind='deploy' AND t.state!='superseded' AND json_type(t.payload,'$.health_check')='object'`, key).Scan(&frozen)
	if e == nil {
		health = json.RawMessage(frozen)
	} else if !errors.Is(e, sql.ErrNoRows) {
		return 0, e
	}
	payload := fields{"executor_id": executor, "manual": false, "auto_update_policy": v.policy, "config_identity": s.Identity, "selection_revision": selectionRulesVersion, "desired_revision": revision, "targets": v.targets, "policy_bindings": v.bindings, "health_check": health}
	if v.after > 0 {
		payload["desired_after_task_id"] = v.after
	}
	body, e := json.Marshal(payload)
	if e != nil {
		return 0, e
	}
	zero := 0
	return enqueueTx(ctx, tx, EnqueueRequest{Kind: "deploy", Label: v.label, ResourceKey: s.ResourceKey, DedupeKey: fmt.Sprintf("deploy:%d", executor), Payload: body, TriggerMode: "automatic", TriggerKey: &key, MaxRetries: &zero, JoinRunning: true, SupersedePending: true}, now)
}

var errDesiredRetryLimit = errors.New("pre_mutation_retry_budget_exhausted")

type desiredRetryDue struct{ at time.Time }

func (*desiredRetryDue) Error() string { return "pre_mutation_retry_deferred" }

// DispatchDesired processes at most one due revision. It never claims a deployment or contacts a runtime.
func (q *Queue) DispatchDesired(ctx context.Context, now time.Time) (int64, error) {
	var id int64
	var held error
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		stamp := fetchStamp(now)
		var executor int64
		var revision string
		e := tx.QueryRowContext(ctx, `SELECT executor_id,desired_state_revision FROM executor_desired_state WHERE pending=1 AND (next_eligible_at IS NULL OR next_eligible_at<=?) ORDER BY updated_at,id LIMIT 1`, stamp).Scan(&executor, &revision)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		s, e := readExecutorSnapshot(ctx, tx, executor, false, true)
		if e == nil {
			id, e = enqueueDesired(ctx, tx, executor, revision, s, now)
		}
		next := now.Add(30 * time.Second)
		complete := false
		var retry *desiredRetryDue
		switch {
		case errors.Is(e, errSnapshotUnsupported), errors.Is(e, errStaleDesired), errors.Is(e, errSSHOwner):
			held = e
			next = now.Add(time.Minute)
		case errors.As(e, &retry):
			next = retry.at
		case errors.Is(e, errDesiredRetryLimit):
			complete = true
		case e != nil:
			return e
		default:
			var state string
			var written, waitingWindow bool
			e = tx.QueryRowContext(ctx, `SELECT state,coalesce(json_extract(result,'$.mutation_started'),attempts>0),coalesce(state='queued' AND NOT approval_pending AND error_code='maintenance_window' AND due_at>?,0) FROM tasks WHERE id=?`, epoch(now), id).Scan(&state, &written, &waitingWindow)
			if e != nil {
				return e
			}
			if waitingWindow && s.Executor["update_mode"] == "maintenance_window" {
				delay, err := deploymentWindowDelay(ctx, tx, executor, now)
				if err != nil {
					return err
				}
				if delay == 0 {
					if _, err = tx.ExecContext(ctx, `UPDATE tasks SET due_at=? WHERE id=?`, epoch(now), id); err != nil {
						return err
					}
				}
			}
			switch state {
			case "succeeded", "skipped", "no_change", "failed", "cancelled":
				complete = true
			case "needs_attention":
				complete = written
			}
		}
		if complete {
			_, e = tx.ExecContext(ctx, `UPDATE executor_desired_state SET pending=0,next_eligible_at=NULL,claimed_by=NULL,claimed_at=NULL,claim_until=NULL,last_completed_revision=?,updated_at=? WHERE executor_id=? AND pending AND desired_state_revision=?`, revision, stamp, executor, revision)
		} else {
			_, e = tx.ExecContext(ctx, `UPDATE executor_desired_state SET next_eligible_at=?,updated_at=? WHERE executor_id=? AND pending AND desired_state_revision=?`, fetchStamp(next), stamp, executor, revision)
		}
		return e
	})
	if e != nil {
		return 0, e
	}
	return id, held
}
