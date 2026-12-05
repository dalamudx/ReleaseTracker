package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/task"
	"slices"
	"strconv"
	"time"
)

// FinalizeReadiness settles an original deployment and its sanitized notification intent together. SSH releases only the verified run's own snapshot; rechecks remain separate.
func (q *Queue) FinalizeReadiness(ctx context.Context) (bool, error) {
	done := false
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		var id, run, executor int64
		var conf, final, res, start, outcome string
		e := tx.QueryRowContext(ctx, `SELECT o.task_id,o.run_id,o.executor_id,o.executor_config,o.finalization,o.result,r.started_at,o.outcome FROM deployment_observations o JOIN tasks t ON t.id=o.task_id JOIN executor_run_history r ON r.id=o.run_id WHERE o.state='finalizing' AND t.kind='deploy' AND t.state='running' AND t.owner IS NULL AND t.lease_until IS NULL AND t.resource_key='readiness:'||t.id AND json_extract(t.result,'$.run_id')=r.id AND json_extract(t.result,'$.mutation_complete')=1 AND json_type(t.payload,'$.observation_task_id') IS NULL AND json_type(o.finalization,'$.recheck_of') IS NULL AND json_extract(t.payload,'$.executor_id')=o.executor_id AND r.executor_id=o.executor_id AND r.status='health_checking' ORDER BY o.due_at,o.task_id LIMIT 1`).Scan(&id, &run, &executor, &conf, &final, &res, &start, &outcome)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		cfg, e := materialJSON(&conf)
		if e != nil {
			return e
		}
		f, e := materialJSON(&final)
		if e != nil {
			return e
		}
		h, e := materialJSON(&res)
		if e != nil {
			return e
		}
		if h["outcome"] != outcome || !slices.Contains([]string{"healthy", "unhealthy", "timeout", "unknown", "unsupported", "superseded"}, outcome) || h["strategy"] != "runtime_native" || h["performed"] != true {
			return errWriteBlocked
		}
		profile, _ := cfg["health_check"].(fields)
		ref, _ := cfg["target_ref"].(fields)
		if cfg["id"] != json.Number(strconv.FormatInt(executor, 10)) {
			return errWriteBlocked
		}
		now := q.now()
		stamp := epoch(now)
		date := now.Local().Format("2006-01-02T15:04:05.999999")
		msg, _ := h["message"].(string)
		if msg == "" {
			msg = "Readiness " + outcome
		}
		status, state, obs := "failed", "failed", "completed"
		var lastError, code any
		if outcome == "healthy" && f["status"] != "failed" {
			status, state, msg = "success", "succeeded", "Deployment ready"
		} else {
			if f["status"] == "failed" {
				if s, ok := f["message"].(string); ok && s != "" {
					msg = s
				}
			}
			code = "readiness_" + outcome
			if outcome == "unsupported" || outcome == "superseded" || outcome == "unknown" {
				state, obs = "needs_attention", "blocked"
			}
			if f["status"] != "failed" && (outcome == "unhealthy" || outcome == "timeout") && profile["failure_policy"] == "mark_degraded" {
				code = "readiness_degraded"
				msg = "degraded: " + msg
				h["failure_policy"] = "mark_degraded"
			}
			lastError = msg
		}
		diagnostics, _ := f["diagnostics"].(fields)
		if diagnostics == nil {
			diagnostics = fields{}
		}
		if ref["mode"] == "ssh_compose" && status == "success" {
			snapshot, e := q.sshSubmittedSnapshot(ctx, tx, id, run, executor)
			if e != nil {
				return e
			}
			if !sameBindingJSON(diagnostics["snapshot_id"], snapshot) {
				return errWriteBlocked
			}
			if _, e = tx.ExecContext(ctx, `UPDATE executor_snapshots SET locked=0,updated_at=? WHERE id=? AND executor_id=? AND executor_run_id=? AND locked=1`, date, snapshot, executor, run); e != nil {
				return e
			}
		}
		diagnostics["health_check"] = h
		dg, e := json.Marshal(diagnostics)
		if e != nil {
			return e
		}
		hb, e := json.Marshal(h)
		if e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE executor_run_history SET status=?,finished_at=?,message=?,diagnostics=?,from_version=?,to_version=? WHERE id=?`, status, date, msg, string(dg), f["from_version"], f["to_version"], run); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO executor_status(executor_id,last_run_at,last_result,last_error,last_version,updated_at) VALUES(?,?,?,?,?,?) ON CONFLICT(executor_id) DO UPDATE SET last_run_at=excluded.last_run_at,last_result=excluded.last_result,last_error=excluded.last_error,last_version=excluded.last_version,updated_at=excluded.updated_at`, executor, date, status, lastError, f["to_version"], date); e != nil {
			return e
		}
		var zone string
		e = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key='system.timezone'`).Scan(&zone)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		loc, e := time.LoadLocation(zone)
		if e != nil || zone == "" || zone == "Local" {
			loc = time.UTC
		}
		utc := func(s string) (string, error) {
			v, e := time.ParseInLocation("2006-01-02T15:04:05", s, loc)
			if e != nil {
				v, e = time.Parse(time.RFC3339Nano, s)
			}
			if e != nil {
				return "", errRunActive
			}
			layout := "2006-01-02T15:04:05Z"
			if v.Nanosecond() != 0 {
				layout = "2006-01-02T15:04:05.000000Z"
			}
			return v.UTC().Format(layout), nil
		}
		beg, e := utc(start)
		if e != nil {
			return e
		}
		end, e := utc(date)
		if e != nil {
			return e
		}
		services, _ := diagnostics["services"].([]any)
		notice := task.ReadinessNotice(fields{"entity": "executor_run", "executor_id": executor, "executor_name": cfg["name"], "tracker_name": cfg["tracker_name"], "tracker_source_id": cfg["tracker_source_id"], "runtime_type": cfg["runtime_type"], "target_mode": ref["mode"], "run_id": run, "status": status, "from_version": f["from_version"], "to_version": f["to_version"], "started_at": beg, "finished_at": end}, services, h)
		nb, e := json.Marshal(notice)
		if e != nil {
			return e
		}
		key := status + ":" + notice["health_check"].(fields)["outcome"].(string)
		if _, e = tx.ExecContext(ctx, `INSERT INTO executor_notification_intents(run_id,final_result,payload,notify_health_result,available_at,created_at) VALUES(?,?,?,?,?,?) ON CONFLICT(run_id,final_result) DO NOTHING`, run, key, string(nb), profile["notify_result"] == true, stamp, stamp); e != nil {
			return e
		}
		var result string
		e = tx.QueryRowContext(ctx, `UPDATE tasks SET state=?,result=json_set(result,'$.phase','completed','$.health_check',json(?)),error_code=?,message=?,updated_at=? WHERE id=? RETURNING result`, state, string(hb), code, msg, stamp, id).Scan(&result)
		if e != nil {
			return e
		}
		r, e := tx.ExecContext(ctx, `UPDATE task_attempts SET state=?,result=?,finished_at=? WHERE task_id=? AND finished_at IS NULL`, state, result, stamp, id)
		if e != nil {
			return e
		}
		if n, e := r.RowsAffected(); e != nil || n != 1 {
			return errRunActive
		}
		if status == "success" {
			if _, e = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.baseline_status','pending','$.baseline_next_attempt',?) WHERE id=?`, stamp, id); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, `UPDATE deployment_observations SET state=?,finished_at=? WHERE task_id=?`, obs, stamp, id)
		done = e == nil
		return e
	})
	return done && e == nil, e
}
