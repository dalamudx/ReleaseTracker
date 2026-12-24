package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/tasklist"
	"strings"
)

const effectiveState = `CASE WHEN approval_pending=1 AND state='queued' THEN 'awaiting_approval' ELSE state END`
const publicTaskColumns = `id,kind,target_label,` + effectiveState + `,max_retries,attempts,due_at,created_at,updated_at,error_code,message,result,cleared_at,approval_pending,payload,coalesce(` + failureStatus + `,'')`

// Use this task's run and plan, never the executor's latest version. Rechecks share the original run.
const taskVersionColumns = `,CASE WHEN (kind='deploy' OR (kind='recover' AND json_extract(payload,'$.snapshot_id') IS NOT NULL)) THEN (
 SELECT json_object('from_version',r.from_version,'to_version',r.to_version,
  'services',CASE WHEN json_valid(r.diagnostics) THEN r.diagnostics->'services' END,
  'same_tag_update',CASE WHEN json_valid(r.diagnostics) THEN json_type(r.diagnostics,'$.same_tag_update') IS 'true' ELSE 0 END)
 FROM executor_run_history r WHERE r.id=json_extract(tasks.result,'$.run_id') AND r.executor_id=json_extract(tasks.payload,'$.executor_id')) END,
 CASE WHEN kind='deploy' AND (state IN ('queued','running','retry_wait') OR json_extract(result,'$.run_id') IS NOT NULL) THEN (
 SELECT CASE WHEN tasks.state IN ('queued','running','retry_wait') THEN p.summary ELSE json_object('same_tag_updates',p.summary->'same_tag_updates') END
 FROM deployment_plans p WHERE p.task_id=tasks.id AND p.executor_id=json_extract(tasks.payload,'$.executor_id')
 AND p.state IN ('pending','blocked','approved','applied')
 AND (p.id=json_extract(tasks.result,'$.deployment_plan_id') OR (json_extract(tasks.result,'$.deployment_plan_id') IS NULL AND p.state IN ('applied','approved')))
 AND json_valid(p.summary) ORDER BY p.id DESC LIMIT 1) END`

func (p *Preview) taskColumns(args []any) (string, []any) {
	if p.legacy {
		return publicTaskColumns + `,NULL,NULL,0,NULL,NULL`, args
	}
	const audit = `,run_now_requested_at,run_now_requested_by`
	if p.now == nil { // Immutable preview, no command routes.
		return publicTaskColumns + taskVersionColumns + `,0` + audit, args
	}
	return publicTaskColumns + taskVersionColumns + `,coalesce(run_now_requested_at IS NULL AND ` + runNowEligible + `,0)` + audit, append([]any{epoch(p.now())}, args...)
}

func (p *Preview) ListTasks(ctx context.Context, f tasklist.Filter) ([]tasklist.Item, int, error) {
	where := "cleared_at IS NULL"
	if f.Category != nil {
		switch *f.Category {
		case "processing":
			where += " AND " + effectiveState + " IN ('queued','awaiting_approval','running','retry_wait')"
		case "completed":
			where += " AND " + effectiveState + " IN ('succeeded','no_change','skipped','cancelled','superseded')"
		case "approval":
			where += " AND " + pendingApproval
		case "unresolved":
			where = unresolvedExecution // Clearing the queue does not acknowledge failures.
		case "attention":
			where += " AND " + needsAttention
		case "running":
			where += " AND state='running'"
		case "failed":
			where += " AND " + effectiveState + " IN ('failed','needs_attention')"
		default:
			return nil, 0, errors.New("invalid category")
		}
	}
	var args []any
	if f.Before != nil {
		where += " AND id<?"
		args = append(args, *f.Before)
	}
	if f.State != nil {
		where += " AND " + effectiveState + "=?"
		args = append(args, *f.State)
	}
	if f.Kind != nil {
		where += " AND kind=?"
		args = append(args, *f.Kind)
	}
	if term := strings.ToLower(strings.TrimSpace(f.Search)); term != "" {
		where += " AND (instr(lower(target_label),?)>0 OR instr(kind,?)>0 OR instr(" + effectiveState + ",?)>0 OR instr(lower(message),?)>0 OR instr(lower(error_code),?)>0 OR instr(CAST(id AS TEXT),?)>0)"
		for range 6 {
			args = append(args, term)
		}
	}
	var total int
	if f.IncludeTotal {
		if err := p.db.QueryRowContext(ctx, "SELECT count(*) FROM tasks WHERE "+where, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	columns, args := p.taskColumns(args)
	rows, err := p.db.QueryContext(ctx, `SELECT `+columns+` FROM tasks WHERE `+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []tasklist.Item{}
	for rows.Next() {
		v, err := scanPublicTask(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, v)
	}
	return items, total, rows.Err()
}

func scanPublicTask(row interface{ Scan(...any) error }) (v tasklist.Item, err error) {
	var result, run, plan sql.NullString
	var payload []byte
	if err = row.Scan(&v.ID, &v.Kind, &v.Label, &v.State, &v.MaxRetries, &v.Attempts, &v.DueAt, &v.CreatedAt, &v.UpdatedAt, &v.ErrorCode, &v.Message, &result, &v.ClearedAt, &v.ApprovalPending, &payload, &v.FailureStatus, &run, &plan, &v.CanRunNow, &v.RunNowRequestedAt, &v.RunNowRequestedBy); err != nil {
		return v, err
	}
	if result.String != "" {
		v.Result = json.RawMessage(result.String)
		if !json.Valid(v.Result) {
			return v, errors.New("invalid task result")
		}
	}
	if v.State == "cancelled" && v.Kind == "deploy" && v.ErrorCode != nil {
		switch *v.ErrorCode {
		case "admission_evidence_unavailable", "kube_manifest_unverified", "deployment_artifact_evidence_unavailable":
			v.ErrorCode, v.Message = nil, nil
		}
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(payload, &fields); err != nil || fields == nil {
		return v, errors.New("invalid task target")
	}
	v.VersionChanges = taskVersionChanges(run.String, plan.String)
	v.Target = map[string]json.RawMessage{}
	for _, k := range []string{"tracker_id", "tracker_name", "source_ids", "executor_id", "snapshot_id"} {
		if val, ok := fields[k]; ok {
			v.Target[k] = val
		}
	}
	return v, nil
}
