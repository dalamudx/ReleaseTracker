package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
)

// Rechecks keep the failed attempt as evidence. A later deployment makes this result historical only.
func settleRecheckRun(ctx context.Context, tx *sql.Tx, id, original, run, executor int64, current, healthy bool, h fields, health, date string, stamp float64) error {
	var raw *string
	if e := tx.QueryRowContext(ctx, `SELECT diagnostics FROM executor_run_history WHERE id=?`, run).Scan(&raw); e != nil {
		return e
	}
	diag, e := materialJSON(raw)
	if e != nil {
		return e
	}
	if diag == nil {
		diag = fields{}
	}
	checks, _ := diag["health_rechecks"].([]any)
	kept := checks[:0]
	for _, v := range checks {
		row, _ := v.(fields)
		if !sameBindingJSON(row["task_id"], id) {
			kept = append(kept, v)
		}
	}
	entry := maps.Clone(h)
	entry["task_id"] = id
	entry["finished_at"] = stamp
	diag["health_recheck"] = h
	diag["health_rechecks"] = append(kept, entry)
	b, e := json.Marshal(diag)
	if e != nil {
		return e
	}
	if !current || !healthy {
		_, e = tx.ExecContext(ctx, `UPDATE executor_run_history SET diagnostics=? WHERE id=?`, string(b), run)
		return e
	}
	_, e = tx.ExecContext(ctx, `UPDATE tasks SET state='succeeded',error_code=NULL,message='Deployment ready after recheck',updated_at=?,result=json_set(json_insert(result,'$.initial_readiness_failure',json_extract(result,'$.health_check')),'$.health_check',json(?),'$.health_recheck',json(?)) WHERE id=? AND state IN ('failed','needs_attention')`, stamp, health, health, original)
	if e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `UPDATE executor_status SET last_result='success',last_error=NULL,updated_at=? WHERE executor_id=? AND last_result IN ('failed','health_checking')`, date, executor); e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, `UPDATE executor_run_history SET status='success',finished_at=?,message='Deployment ready after recheck',diagnostics=? WHERE id=?`, date, string(b), run)
	return e
}
