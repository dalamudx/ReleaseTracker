package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

type watchInput struct {
	run, executor                         int64
	config, verification, state, identity string
	interval                              int
}

const watchCandidates = ` FROM deployment_observations o JOIN executor_run_history h ON h.id=o.run_id AND h.executor_id=o.executor_id JOIN tasks t ON t.id=o.task_id
 JOIN settings p ON p.key='system.runtime_health_interval_seconds' LEFT JOIN settings s ON s.key='runtime_health.'||o.executor_id
 WHERE o.state='completed' AND o.outcome='healthy' AND h.status='success'
 AND h.id=(SELECT max(id) FROM executor_run_history WHERE executor_id=o.executor_id AND status!='skipped')
 AND o.task_id=(SELECT max(task_id) FROM deployment_observations WHERE run_id=o.run_id AND state='completed' AND outcome='healthy')`

func readWatchInput(ctx context.Context, tx *sql.Tx, task int64) (watchInput, error) {
	var w watchInput
	var interval string
	err := tx.QueryRowContext(ctx, `SELECT o.run_id,o.executor_id,o.executor_config,o.verification,coalesce(s.value,''),json_extract(t.payload,'$.config_identity'),p.value`+watchCandidates+` AND o.task_id=?
 AND NOT EXISTS(SELECT 1 FROM settings WHERE key='restore.review_required')
 AND NOT EXISTS(SELECT 1 FROM tasks a LEFT JOIN deployment_observations b ON b.task_id=a.id WHERE a.kind IN ('deploy','recover')
 AND (a.state='running' OR a.state='needs_attention' AND coalesce(json_extract(a.result,'$.mutation_started'),a.attempts>0)=1)
 AND (json_extract(a.payload,'$.executor_id')=o.executor_id OR `+mutationScopesConflict("CASE WHEN b.state IN ('waiting','finalizing','blocked') THEN 'deployment-mutations:'||b.resource_scope ELSE a.resource_key END", "'deployment-mutations:'||o.resource_scope")+`))`, task).Scan(&w.run, &w.executor, &w.config, &w.verification, &w.state, &w.identity, &interval)
	if err != nil {
		return w, err
	}
	raw := strings.TrimSpace(interval)
	if raw == "" || strings.Trim(raw, "0123456789") != "" {
		return w, sql.ErrNoRows
	}
	w.interval, err = strconv.Atoi(raw)
	if err != nil || w.interval < 300 || w.interval > 86400 {
		return w, sql.ErrNoRows
	}
	s, err := readExecutorSnapshot(ctx, tx, w.executor, true, true)
	if err != nil {
		return w, err
	}
	if s.Identity != w.identity || s.Health["readiness_enabled"] != true || s.Connection["enabled"] != true {
		return w, sql.ErrNoRows
	}
	return w, nil
}

// InspectRuntimeHealth runs one inspection tick, oldest checks first. Failed or stale rows do not starve other executors.
func (q *Queue) InspectRuntimeHealth(ctx context.Context, probe readiness.Probe) (int, error) {
	if probe == nil {
		return 0, readiness.ErrObservation
	}
	rows, err := q.db.QueryContext(ctx, `SELECT o.task_id`+watchCandidates+` AND CAST(p.value AS INTEGER) BETWEEN 300 AND 86400 ORDER BY CASE WHEN json_valid(s.value) THEN coalesce(json_extract(s.value,'$.checked_at'),0) ELSE 0 END,o.task_id`)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	checked := 0
	var firstErr error
	for _, id := range ids {
		saved, err := q.CheckRuntimeHealth(ctx, id, probe)
		if ctx.Err() != nil {
			return checked, ctx.Err()
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if saved {
			checked++
			if checked == 16 {
				break
			}
		}
	}
	return checked, firstErr
}

// CheckRuntimeHealth updates only the monitoring setting and subscribed operational-alert outbox.
func (q *Queue) CheckRuntimeHealth(ctx context.Context, task int64, probe readiness.Probe) (bool, error) {
	if probe == nil {
		return false, readiness.ErrObservation
	}
	var before watchInput
	err := q.transaction(ctx, func(tx *sql.Tx) error { var e error; before, e = readWatchInput(ctx, tx, task); return e })
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var state readiness.WatchState
	if json.Unmarshal([]byte(before.state), &state) != nil {
		state = readiness.WatchState{}
	}
	now := q.now()
	at := epoch(now)
	if !state.Due(before.run, at, before.interval) {
		return false, nil
	}
	cfg, err := materialJSON(&before.config)
	if err != nil {
		return false, err
	}
	v, err := materialJSON(&before.verification)
	if err != nil {
		return false, err
	}
	profile, _ := cfg["health_check"].(fields)
	n, _ := profile["readiness_attempt_timeout_seconds"].(json.Number)
	seconds, err := n.Int64()
	if err != nil || seconds < 1 || seconds > 3600 {
		return false, readiness.ErrObservation
	}
	p, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	sample, err := q.applicationProbe(probe, before.executor, before.run)(p, cfg, v)
	if err != nil || p.Err() != nil && sample["message"] != "probe_timeout" {
		sample = nil
	}
	cancel()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	next := state.AfterProbe(before.run, at, sample)
	raw, err := json.Marshal(next)
	if err != nil {
		return false, err
	}
	saved := false
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		current, e := readWatchInput(ctx, tx, task)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		if current != before {
			return nil
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, fmt.Sprintf("runtime_health.%d", before.executor), string(raw), fetchStamp(now))
		if e != nil {
			return e
		}
		recovered := next.Outcome == "healthy" && state.RunID == before.run && state.Failures >= 3 && state.Incident != nil
		if next.Failures >= 3 || recovered {
			incident, suffix := next.Incident, ""
			message, reason := "Runtime health could not be confirmed after deployment", next.Reason
			if reason == "" {
				reason = "runtime_" + next.Outcome
			}
			if recovered {
				incident, suffix = state.Incident, ":recovered"
				message, reason = "Post-deployment runtime check passed again", "runtime_recovered"
			}
			key := fmt.Sprintf("system|runtime_health:%d:%d:%s%s", before.executor, before.run, *incident, suffix)
			msg, e := json.Marshal(fields{"_system": true, "tracker_name": "ReleaseTracker", "entity": "runtime_health", "executor_name": cfg["name"], "error": message, "reason": reason, "services": next.Services, "consecutive_failures": next.Failures})
			if e != nil {
				return e
			}
			_, e = tx.ExecContext(ctx, `INSERT INTO release_notification_outbox(notifier_id,event,dedupe_key,release,available_at,created_at) SELECT id,'error',?,?,?,? FROM notifiers n WHERE enabled AND type IN ('webhook','wecom','feishu','dingtalk','discord','slack','telegram') AND EXISTS(SELECT 1 FROM json_each(n.events) WHERE value='error') ON CONFLICT DO NOTHING`, key, string(msg), at, at)
			if e != nil {
				return e
			}
		}
		saved = true
		return nil
	})
	return saved && err == nil, err
}
