package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
)

// Queued also covers approval, evidence backoff and other deferred work.
const runNowEligible = `kind='deploy' AND state='queued' AND approval_pending=0 AND attempts=0
	AND owner IS NULL AND lease_until IS NULL AND cleared_at IS NULL
	AND (error_code='maintenance_window' OR (error_code IS NULL AND due_at<=?))
	AND coalesce(json_extract(result,'$.mutation_started'),0)=0 AND json_extract(result,'$.run_id') IS NULL
	AND NOT EXISTS (SELECT 1 FROM task_attempts a WHERE a.task_id=tasks.id)
	AND NOT EXISTS (SELECT 1 FROM deployment_observations o WHERE o.task_id=tasks.id)
	AND NOT EXISTS (SELECT 1 FROM settings WHERE key='restore.review_required')
	AND EXISTS (SELECT 1 FROM executors e JOIN deployment_environments r ON r.id=e.deployment_environment_id
		WHERE e.id=json_extract(tasks.payload,'$.executor_id') AND e.enabled AND r.enabled)`

func verifyQueuedTarget(ctx context.Context, tx *sql.Tx, executor int64, p fields, resource string) (deploymentSnapshot, error) {
	manual := p["manual"] == true
	s, err := readExecutorSnapshot(ctx, tx, executor, manual, true)
	if err != nil {
		return s, err
	}
	if s.Identity != p["config_identity"] || s.ResourceKey != resource {
		return s, errPayloadChanged
	}
	if manual {
		err = verifyLegacyManual(ctx, tx, p, resource)
	} else {
		err = verifyAutomaticTargets(ctx, tx, p)
	}
	return s, err
}

func (q *Queue) Wakeups() <-chan struct{} { return q.wake }

func (q *Queue) RunTaskNow(ctx context.Context, token string, id int64) error {
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		admin, err := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true)
		if err != nil {
			return err
		}
		if q.legacy {
			return taskmgmt.ErrRunNow
		}
		var eligible, requested bool
		var raw, resource string
		now := epoch(q.now())
		err = tx.QueryRowContext(ctx, `SELECT coalesce(`+runNowEligible+`,0),run_now_requested_at IS NOT NULL,payload,resource_key FROM tasks WHERE id=?`, now, id).Scan(&eligible, &requested, &raw, &resource)
		if errors.Is(err, sql.ErrNoRows) {
			return taskmgmt.ErrMissing
		}
		if err != nil {
			return err
		}
		if !eligible {
			return taskmgmt.ErrRunNow
		}
		p, err := materialJSON(&raw)
		if err != nil {
			return err
		}
		number, ok := p["executor_id"].(json.Number)
		if !ok {
			return taskmgmt.ErrRunNowStale
		}
		executor, err := number.Int64()
		if err != nil || p["selection_revision"] != json.Number(strconv.Itoa(selectionRulesVersion)) {
			return taskmgmt.ErrRunNowStale
		}
		if _, err = verifyQueuedTarget(ctx, tx, executor, p, resource); err != nil {
			if errors.Is(err, errPayloadChanged) || errors.Is(err, errStaleDesired) || errors.Is(err, errNoManualTarget) ||
				errors.Is(err, errSnapshotUnsupported) || errors.Is(err, errSSHOwner) || errors.Is(err, sql.ErrNoRows) ||
				errors.Is(err, ErrChooseImageSource) || errors.Is(err, ErrImageSourceRequired) || errors.Is(err, errInventoryBackfill) {
				return taskmgmt.ErrRunNowStale
			}
			return err
		}
		if requested {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET run_now_requested_at=?,run_now_requested_by=?,due_at=?,updated_at=?,error_code=NULL WHERE id=?`, now, admin.Username, now, now, id)
		return err
	})
	if err == nil {
		select {
		case q.wake <- struct{}{}:
		default:
		}
	}
	return err
}
