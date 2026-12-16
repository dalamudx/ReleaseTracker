package sqlite

import (
	"context"
	"database/sql"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/observability"
)

// Keep drill-down filters and counts identical, including failures from scoped checks.
const failedTracker = `t.enabled=1 AND NOT EXISTS (
	SELECT 1 FROM tasks WHERE resource_key='tracker:'||t.id AND kind='fetch' AND cleared_at IS NULL AND state IN ('queued','running','retry_wait')
) AND (EXISTS (SELECT 1 FROM tracker_status WHERE name=t.name AND error<>'') OR EXISTS (
	SELECT 1 FROM aggregate_tracker_sources s WHERE s.aggregate_tracker_id=t.id AND s.enabled=1 AND
	(SELECT status FROM source_fetch_runs WHERE tracker_source_id=s.id AND status IN ('success','failed') AND finished_at IS NOT NULL ORDER BY id DESC LIMIT 1)='failed'
))`

const execution = `kind IN ('deploy','recover') AND json_extract(payload,'$.executor_id') IN (SELECT id FROM executors)`
const blockedPlan = `(coalesce(json_extract(result,'$.deployment_plan_state'),'')='blocked' OR coalesce(error_code,'')='target_identity_changed')`
const awaitingReview = `(` + effectiveState + `)='awaiting_approval'`
const pendingApproval = execution + ` AND ` + awaitingReview + ` AND NOT ` + blockedPlan
const needsAttention = execution + ` AND (state='needs_attention' OR (` + awaitingReview + ` AND ` + blockedPlan + `))`

// A recheck only settles an incident when it updates the original deployment.
// Rank actual attempts, not enqueue order or timestamps changed by later bookkeeping.
const unresolvedExecution = `state='failed' AND kind IN ('deploy','recover') AND json_extract(result,'$.failure_resolution') IS NULL AND id IN (
	SELECT id FROM (
		SELECT t.id, row_number() OVER (PARTITION BY json_extract(t.payload,'$.executor_id')
			ORDER BY coalesce(a.started_at,t.created_at) DESC,a.id DESC,t.id DESC) AS position
		FROM tasks t
		LEFT JOIN task_attempts a ON a.task_id=t.id AND a.attempt=t.attempts
		WHERE t.kind IN ('deploy','recover') AND t.state IN ('failed','succeeded')
		AND json_extract(t.payload,'$.executor_id') IN (SELECT id FROM executors WHERE enabled=1)
		AND json_extract(t.payload,'$.action') IS NOT 'readiness_recheck'
	) WHERE position=1
)`

const failureProcessing = `EXISTS (
	SELECT 1 FROM tasks active WHERE active.kind IN ('deploy','recover') AND active.state IN ('queued','running','retry_wait')
	AND active.approval_pending=0 AND json_extract(active.payload,'$.executor_id') IS NOT NULL
	AND json_extract(active.payload,'$.executor_id')=json_extract(tasks.payload,'$.executor_id')
	AND (json_extract(active.payload,'$.action') IS NOT 'readiness_recheck' OR json_extract(active.payload,'$.observation_task_id')=tasks.id
		OR json_extract(tasks.result,'$.run_id')=(SELECT json_extract(result,'$.run_id') FROM tasks WHERE id=json_extract(active.payload,'$.observation_task_id')))
)`

const failureStatus = `CASE WHEN ` + unresolvedExecution + ` THEN CASE WHEN ` + failureProcessing + ` THEN 'processing' ELSE 'open' END END`

func dashboardActivity(ctx context.Context, tx *sql.Tx) (observability.ReleaseStats, error) {
	s := observability.ReleaseStats{RecentExecutions: []observability.RecentExecution{}}
	err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE enabled=1),count(*) FILTER (WHERE `+failedTracker+`) FROM aggregate_trackers t`).Scan(&s.EnabledTrackers, &s.FailedTrackers)
	if err != nil {
		return s, err
	}
	err = tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE enabled=1) FROM executors`).Scan(&s.TotalExecutors, &s.EnabledExecutors)
	if err != nil {
		return s, err
	}
	err = tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE `+pendingApproval+`),count(*) FILTER (WHERE `+needsAttention+`),
		count(*) FILTER (WHERE state='running') FROM tasks
		WHERE cleared_at IS NULL AND state IN ('queued','awaiting_approval','needs_attention','running')`).Scan(&s.PendingApprovals, &s.NeedsAttention, &s.RunningTasks)
	if err != nil {
		return s, err
	}
	err = tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE `+failureProcessing+`)
		FROM tasks WHERE `+unresolvedExecution).Scan(&s.FailedExecutions, &s.FailuresInFlight)
	if err != nil {
		return s, err
	}
	rows, err := tx.QueryContext(ctx, `WITH recent AS (
		SELECT id FROM tasks WHERE cleared_at IS NULL AND kind IN ('deploy','recover') ORDER BY updated_at DESC,id DESC LIMIT 5
	)
	SELECT tasks.id,kind,target_label,CASE WHEN `+awaitingReview+` AND `+blockedPlan+` THEN 'blocked' ELSE `+effectiveState+` END,tasks.updated_at,
		coalesce(r.from_version,''),coalesce(r.to_version,''),
		CASE WHEN json_valid(r.diagnostics) THEN json_type(r.diagnostics,'$.same_tag_update') IS 'true' ELSE 0 END
		FROM recent JOIN tasks ON tasks.id=recent.id
		LEFT JOIN executor_run_history r ON r.id=json_extract(tasks.result,'$.run_id') AND r.executor_id=json_extract(tasks.payload,'$.executor_id')
		ORDER BY tasks.updated_at DESC,tasks.id DESC`)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var item observability.RecentExecution
		if err := rows.Scan(&item.ID, &item.Kind, &item.Label, &item.State, &item.UpdatedAt, &item.FromVersion, &item.ToVersion, &item.SameTagUpdate); err != nil {
			return s, err
		}
		s.RecentExecutions = append(s.RecentExecutions, item)
	}
	return s, rows.Err()
}
