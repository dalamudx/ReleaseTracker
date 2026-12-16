package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/task"
	"slices"
	"strconv"
	"time"
)

// FinalizeReadiness settles the observer's task and sanitized notification in one transaction.
func (q *Queue) FinalizeReadiness(ctx context.Context) (bool, error) {
	done := false
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		var id, run, executor int64
		var conf, final, res, start, outcome, verification string
		var parent *int64
		e := tx.QueryRowContext(ctx, `SELECT o.task_id,o.run_id,o.executor_id,o.executor_config,o.finalization,o.result,r.started_at,o.outcome,parent.task_id,o.verification`+observableReadiness+` AND o.state='finalizing' AND (parent.task_id IS NOT NULL OR json_extract(t.result,'$.mutation_complete')=1) ORDER BY o.due_at,o.task_id LIMIT 1`).Scan(&id, &run, &executor, &conf, &final, &res, &start, &outcome, &parent, &verification)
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
		var code any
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
		}
		original := id
		current := true
		if parent != nil {
			e = tx.QueryRowContext(ctx, `SELECT t.id, r.id=(SELECT max(id) FROM executor_run_history WHERE executor_id=r.executor_id)`+recheckDeployment, run, executor, *parent).Scan(&original, &current)
			if e != nil {
				return e
			}
		}
		diagnostics, _ := f["diagnostics"].(fields)
		if diagnostics == nil {
			diagnostics = fields{}
		}
		kind := str(cfg["deployment_environment_type"])
		if status == "success" && ref["mode"] == "helm_release" {
			v, err := materialJSON(&verification)
			if err != nil {
				return err
			}
			target, _ := v["target"].(fields)
			if target["workloads"] != nil {
				_, reason, err := legacyHelmVersion(ctx, tx.QueryRowContext, executor, run, cfg, v)
				if err != nil {
					return err
				}
				if reason != "" {
					current = false
					status, state, obs, outcome = "failed", "needs_attention", "blocked", "superseded"
					msg, code = reason, "readiness_superseded"
					h["outcome"], h["message"], h["services"] = outcome, msg, []any{}
				}
			}
		}
		if current && status == "success" && (kind == "docker" || kind == "podman") && ref["mode"] == "container" {
			// Fence a rebind between the last successful probe and this commit.
			var valid int
			key := "$." + kind + "_submission"
			var candidate *string
			e := tx.QueryRowContext(ctx, `SELECT json_type(t.payload,?) IS NULL OR (e.enabled=1 AND e.deployment_environment_type=? AND e.deployment_environment_id=? AND json_extract(e.target_ref,'$.mode')='container' AND json_extract(e.target_ref,'$.container_id')=json_extract(t.payload,?) AND coalesce(json_extract(e.target_ref,'$.container_name'),'')=?),json_extract(t.payload,?) FROM tasks t JOIN executors e ON e.id=? WHERE t.id=?`, key, kind, cfg["deployment_environment_id"], key+".candidate_id", str(ref["container_name"]), key+".candidate_id", executor, original).Scan(&valid, &candidate)
			if e != nil {
				return e
			}
			if kind == "podman" && valid == 1 && candidate != nil {
				ok, e := podmanTransitionCurrent(ctx, tx, executor, run, *candidate)
				if e != nil {
					return e
				}
				if !ok {
					valid = 0
				}
			}
			if valid != 1 {
				current = false
				status, state, obs, outcome = "failed", "needs_attention", "blocked", "superseded"
				msg = "Container binding changed after verification"
				code = "readiness_superseded"
				h["outcome"], h["message"], h["services"] = outcome, msg, []any{}
			}
		}
		if current && status == "success" && (kind == "docker" || kind == "podman") && ref["mode"] == "docker_compose" {
			if p, _ := diagnostics["readiness_context"].(fields); p["peer_hash"] != nil {
				fresh, _, e := q.composeObservationPoint(ctx, tx, original, executor, run)
				if e != nil && !errors.Is(e, errPayloadChanged) && !errors.Is(e, errSnapshotUnsupported) && !errors.Is(e, sql.ErrNoRows) {
					return e
				}
				if e != nil || !sameBindingJSON(fresh, p) {
					current = false
					status, state, obs, outcome = "failed", "needs_attention", "blocked", "superseded"
					msg = "Compose binding changed after verification"
					code = "readiness_superseded"
					h["outcome"], h["message"], h["services"] = outcome, msg, []any{}
				}
			}
		}
		if current && ref["mode"] == "ssh_compose" && status == "success" {
			snapshot, e := q.sshSubmittedSnapshot(ctx, tx, original, run, executor)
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
		hb, e := json.Marshal(h)
		if e != nil {
			return e
		}
		if parent != nil {
			// In-flight legacy checks may have updated an intermediate task instead of the deployment.
			if *parent != original || !current && outcome == "superseded" {
				if _, e = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.health_recheck',json(?)),updated_at=? WHERE id=?`, string(hb), stamp, original); e != nil {
					return e
				}
			}
			if e = settleRecheckRun(ctx, tx, id, original, run, executor, current, status == "success", h, string(hb), date, stamp); e != nil {
				return e
			}
		}
		resultRun := runSettlement{
			run: run, executor: executor, start: start, status: status, message: msg,
			from: f["from_version"], to: f["to_version"], cfg: cfg, diagnostics: diagnostics,
			health: h, recheck: parent != nil, historical: !current,
		}
		if e = resultRun.save(ctx, tx, now); e != nil {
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
		if parent != nil && current && status == "success" {
			if _, e = tx.ExecContext(ctx, `UPDATE tasks SET state='failed',error_code='readiness_reconciled',updated_at=? WHERE state='needs_attention' AND id IN (SELECT task_id FROM deployment_observations WHERE run_id=? AND executor_id=?)`, stamp, run, executor); e != nil {
				return e
			}
		}
		if status == "success" {
			if _, e = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.baseline_status','pending','$.baseline_next_attempt',?) WHERE id=?`, stamp, original); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, `UPDATE deployment_observations SET state=?,outcome=?,result=?,finished_at=? WHERE task_id=?`, obs, outcome, string(hb), stamp, id)
		done = e == nil
		if e == nil && parent != nil && obs == "blocked" {
			return compactReadinessBlocks(ctx, tx, run)
		}
		return e
	})
	return done && e == nil, e
}

// Run history, the executor list and delivery intent must agree at commit.
type runSettlement struct {
	run, executor            int64
	start, status            string
	message                  any
	from, to                 any
	cfg, diagnostics, health fields
	recheck, historical      bool
}

func (r runSettlement) save(ctx context.Context, tx *sql.Tx, now time.Time) error {
	run, executor, status, start := r.run, r.executor, r.status, r.start
	diagnostics, cfg, h := r.diagnostics, r.cfg, r.health
	ref, _ := cfg["target_ref"].(fields)
	profile, _ := cfg["health_check"].(fields)
	stamp, date := epoch(now), now.Local().Format("2006-01-02T15:04:05.999999")
	if !r.recheck {
		var diag any
		if diagnostics != nil {
			diagnostics["health_check"] = h
			b, err := json.Marshal(diagnostics)
			if err != nil {
				return err
			}
			diag = string(b)
		}
		res, err := tx.ExecContext(ctx, `UPDATE executor_run_history SET status=?,finished_at=?,message=coalesce(?,message),diagnostics=coalesce(?,diagnostics),from_version=?,to_version=? WHERE id=? AND executor_id=? AND finished_at IS NULL`, status, date, r.message, diag, r.from, r.to, run, executor)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errRunActive
		}
		if !r.historical {
			var lastError any
			if status == "failed" {
				lastError = r.message
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO executor_status(executor_id,last_run_at,last_result,last_error,last_version,updated_at) VALUES(?,?,?,?,?,?) ON CONFLICT(executor_id) DO UPDATE SET last_run_at=excluded.last_run_at,last_result=excluded.last_result,last_error=excluded.last_error,last_version=coalesce(excluded.last_version,executor_status.last_version),updated_at=excluded.updated_at`, executor, date, status, lastError, r.to, date); err != nil {
				return err
			}
		}
	}
	if r.historical {
		return nil
	}
	var zone string
	e := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key='system.timezone'`).Scan(&zone)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	loc, e := time.LoadLocation(zone)
	if e != nil || zone == "" || zone == "Local" {
		loc = time.UTC
	}
	if r.recheck {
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
	meta := fields{"executor_id": executor, "executor_name": cfg["name"], "deployment_environment_type": cfg["deployment_environment_type"], "target_mode": ref["mode"], "run_id": run, "from_version": r.from, "to_version": r.to, "started_at": beg}
	if r.recheck {
		meta["entity"] = "executor_health_recheck"
		meta["status"] = "readiness_recheck_failed"
		if status == "success" {
			meta["status"] = "readiness_recovered"
		}
		services = nil
	} else {
		meta["entity"] = "executor_run"
		meta["status"] = status
		meta["tracker_name"] = cfg["tracker_name"]
		meta["tracker_source_id"] = cfg["tracker_source_id"]
		meta["finished_at"] = end
	}
	notice := task.ReadinessNotice(meta, services, h)
	nb, e := json.Marshal(notice)
	if e != nil {
		return e
	}
	key := str(meta["status"]) + ":" + notice["health_check"].(fields)["outcome"].(string)
	if _, e = tx.ExecContext(ctx, `INSERT INTO executor_notification_intents(run_id,final_result,payload,notify_health_result,available_at,created_at) VALUES(?,?,?,?,?,?) ON CONFLICT(run_id,final_result) DO NOTHING`, run, key, string(nb), h["performed"] == true && profile["notify_result"] == true, stamp, stamp); e != nil {
		return e
	}
	return nil
}
