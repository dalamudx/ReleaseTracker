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

func (p *Preview) taskColumns(args []any) (string, []any) {
	if p.legacy {
		return publicTaskColumns + `,0,NULL,NULL`, args
	}
	const audit = `,run_now_requested_at,run_now_requested_by`
	if p.now == nil { // Immutable preview, no command routes.
		return publicTaskColumns + `,0` + audit, args
	}
	return publicTaskColumns + `,coalesce(run_now_requested_at IS NULL AND ` + runNowEligible + `,0)` + audit, append([]any{epoch(p.now())}, args...)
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
	var result sql.NullString
	var payload []byte
	if err = row.Scan(&v.ID, &v.Kind, &v.Label, &v.State, &v.MaxRetries, &v.Attempts, &v.DueAt, &v.CreatedAt, &v.UpdatedAt, &v.ErrorCode, &v.Message, &result, &v.ClearedAt, &v.ApprovalPending, &payload, &v.FailureStatus, &v.CanRunNow, &v.RunNowRequestedAt, &v.RunNowRequestedBy); err != nil {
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
	v.Target = map[string]json.RawMessage{}
	for _, k := range []string{"tracker_id", "tracker_name", "source_ids", "executor_id", "snapshot_id"} {
		if val, ok := fields[k]; ok {
			v.Target[k] = val
		}
	}
	return v, nil
}
