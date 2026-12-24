package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/healthprobe"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

func (q *Queue) applicationProbe(native readiness.Probe, executor, run int64) readiness.Probe {
	p := func(ctx context.Context, cfg, v fields) (fields, error) {
		ref, _ := cfg["target_ref"].(fields)
		target, _ := v["target"].(fields)
		if ref["mode"] == "helm_release" && target["workloads"] != nil && target["revision_uid"] == nil {
			version, reason, err := legacyHelmVersion(ctx, q.db.QueryRowContext, executor, run, cfg, v)
			if err != nil {
				return nil, err
			}
			if reason != "" {
				outcome := "unsupported"
				if reason == "Helm deployment target changed" {
					outcome = "superseded"
				}
				return fields{"outcome": outcome, "message": reason, "services": []any{}}, nil
			}
			v["legacy_helm_chart_version"] = version
		} else if ref["mode"] == "helm_release" && target["workloads"] == nil && target["revision_uid"] != nil {
			// Older revision receipts only have a deployment marker, not controller UIDs.
			var task string
			if err := q.db.QueryRowContext(ctx, `SELECT CAST(o.task_id AS TEXT) FROM deployment_observations o JOIN tasks t ON t.id=o.task_id WHERE o.executor_id=? AND o.run_id=? AND t.kind='deploy'`, executor, run).Scan(&task); err != nil {
				return nil, err
			}
			v["helm_deployment_id"] = task
		}
		return native(ctx, cfg, v)
	}
	c := &q.Outbound
	return healthprobe.WithApplication(p, c.Probe, func(ctx context.Context, executor, verification fields) (string, error) {
		return q.containerApplicationProbe(ctx, executor, verification, c.Probe)
	})
}

// A recovery task can own an observation only through a finished parent from the same run.
const observableReadiness = ` FROM deployment_observations o JOIN tasks t ON t.id=o.task_id JOIN executor_run_history r ON r.id=o.run_id
LEFT JOIN deployment_observations parent ON parent.task_id=json_extract(t.payload,'$.observation_task_id') AND parent.task_id<t.id AND parent.executor_id=o.executor_id AND parent.run_id=o.run_id
WHERE t.state='running' AND t.owner IS NULL AND t.lease_until IS NULL AND t.resource_key='readiness:'||t.id AND json_extract(t.result,'$.run_id')=o.run_id AND json_extract(t.payload,'$.executor_id')=o.executor_id AND r.executor_id=o.executor_id AND (
(t.kind='deploy' AND json_type(t.payload,'$.observation_task_id') IS NULL AND json_type(o.finalization,'$.recheck_of') IS NULL AND r.status='health_checking') OR
(t.kind='recover' AND json_extract(t.payload,'$.action')='readiness_recheck' AND json_type(t.result,'$.readiness_recheck')='true' AND json_extract(o.finalization,'$.recheck_of')=parent.task_id AND parent.state IN ('completed','blocked') AND parent.outcome!='healthy' AND EXISTS(SELECT 1 FROM tasks p WHERE p.id=parent.task_id AND p.kind IN ('deploy','recover') AND json_extract(p.payload,'$.executor_id')=parent.executor_id AND json_extract(p.result,'$.run_id')=parent.run_id)))`

// ObserveReadiness samples the frozen deployment without holding the SQLite transaction.
func (q *Queue) ObserveReadiness(ctx context.Context, probe readiness.Probe) (bool, error) {
	var id, run, executor int64
	var conf, verification string
	var previous *string
	var due float64
	var parent *int64
	var o readiness.Observation
	e := q.db.QueryRowContext(ctx, `SELECT o.task_id,o.run_id,o.executor_id,o.executor_config,o.verification,o.result,o.started_at,o.deadline,o.due_at,o.stable_since,parent.task_id`+observableReadiness+` AND o.state='waiting' AND o.due_at<=? ORDER BY o.due_at,o.task_id LIMIT 1`, epoch(q.now())).Scan(&id, &run, &executor, &conf, &verification, &previous, &o.Started, &o.Deadline, &due, &o.Stable, &parent)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if o.Executor, e = materialJSON(&conf); e != nil {
		return false, e
	}
	if o.Verification, e = materialJSON(&verification); e != nil {
		return false, e
	}
	if o.Previous, e = materialJSON(previous); e != nil {
		return false, e
	}
	o.Recheck = parent != nil
	if submitted, _ := o.Verification["readiness_context"].(fields); (o.Executor["deployment_environment_type"] == "docker" || o.Executor["deployment_environment_type"] == "podman") && submitted["candidate_id"] != nil {
		probe = q.dockerDeploymentReadiness
	}
	if p, _ := o.Verification["readiness_context"].(fields); (o.Executor["deployment_environment_type"] == "docker" || o.Executor["deployment_environment_type"] == "podman") && p["members"] != nil && p["peer_hash"] != nil {
		probe = q.composeDeploymentReadiness
	}
	dec, e := readiness.Evaluate(ctx, o, q.now, q.applicationProbe(probe, executor, run))
	if e != nil {
		return false, e
	}
	res, e := json.Marshal(dec.Result)
	if e != nil {
		return false, e
	}
	v, e := json.Marshal(dec.Verification)
	if e != nil {
		return false, e
	}
	saved := false
	e = q.transaction(ctx, func(tx *sql.Tx) error {
		// Revalidate task and parent ownership after the remote read.
		var live int64
		err := tx.QueryRowContext(ctx, `SELECT o.task_id`+observableReadiness+` AND o.state='waiting' AND o.task_id=? AND parent.task_id IS ?`, id, parent).Scan(&live)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		r, e := tx.ExecContext(ctx, `UPDATE deployment_observations SET state=?,outcome=?,result=?,verification=?,due_at=?,deadline=?,stable_since=? WHERE task_id=? AND run_id=? AND executor_id=? AND state='waiting' AND due_at=? AND deadline=? AND verification=? AND executor_config=? AND result IS ?`, dec.State, dec.Outcome, string(res), string(v), dec.Due, dec.Deadline, dec.Stable, id, run, executor, due, o.Deadline, verification, conf, previous)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil || n != 1 {
			return e
		}
		now := epoch(q.now())
		r, e = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.phase','health_checking','$.health_check',json(?)),updated_at=? WHERE id=?`, string(res), now, id)
		if e != nil {
			return e
		}
		n, e = r.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return errLeaseLost
		}
		key := "$.health_check"
		if parent != nil {
			key = "$.health_recheck"
			if _, e = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.health_recheck',json(?)),updated_at=? WHERE id=?`, string(res), now, *parent); e != nil {
				return e
			}
		}
		r, e = tx.ExecContext(ctx, `UPDATE executor_run_history SET diagnostics=json_set(coalesce(diagnostics,'{}'),?,json(?)) WHERE id=? AND executor_id=?`, key, string(res), run, executor)
		if e != nil {
			return e
		}
		n, e = r.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return errRunActive
		}
		saved = true
		return nil
	})
	return saved && e == nil, e
}
