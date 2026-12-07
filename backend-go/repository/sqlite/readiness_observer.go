package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/healthprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/outboundhttp"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
)

func (q *Queue) applicationProbe(p readiness.Probe) readiness.Probe {
	c := outboundhttp.Client{Setting: func(ctx context.Context, key string) (string, error) {
		var raw string
		e := q.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM settings WHERE key=?),'')`, key).Scan(&raw)
		return raw, e
	}}
	return healthprobe.WithApplication(p, c.Probe)
}

// ObserveReadiness runs one due original deployment's read-only probe outside SQLite. Finalization and operator rechecks have separate owners.
func (q *Queue) ObserveReadiness(ctx context.Context, probe readiness.Probe) (bool, error) {
	var id, run, executor int64
	var conf, verification string
	var previous *string
	var due float64
	var o readiness.Observation
	e := q.db.QueryRowContext(ctx, `SELECT o.task_id,o.run_id,o.executor_id,o.executor_config,o.verification,o.result,o.started_at,o.deadline,o.due_at,o.stable_since FROM deployment_observations o JOIN tasks t ON t.id=o.task_id JOIN executor_run_history r ON r.id=o.run_id WHERE o.state='waiting' AND o.due_at<=? AND t.kind='deploy' AND t.state='running' AND t.owner IS NULL AND t.lease_until IS NULL AND json_type(t.payload,'$.observation_task_id') IS NULL AND t.resource_key='readiness:'||t.id AND json_extract(t.result,'$.run_id')=o.run_id AND json_extract(t.payload,'$.executor_id')=o.executor_id AND r.executor_id=o.executor_id AND r.status='health_checking' ORDER BY o.due_at,o.task_id LIMIT 1`, epoch(q.now())).Scan(&id, &run, &executor, &conf, &verification, &previous, &o.Started, &o.Deadline, &due, &o.Stable)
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
	dec, e := readiness.Evaluate(ctx, o, q.now, q.applicationProbe(probe))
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
		r, e := tx.ExecContext(ctx, `UPDATE deployment_observations SET state=?,outcome=?,result=?,verification=?,due_at=?,deadline=?,stable_since=? WHERE task_id=? AND run_id=? AND executor_id=? AND state='waiting' AND due_at=? AND deadline=? AND verification=? AND executor_config=? AND result IS ?`, dec.State, dec.Outcome, string(res), string(v), dec.Due, dec.Deadline, dec.Stable, id, run, executor, due, o.Deadline, verification, conf, previous)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil || n != 1 {
			return e
		}
		now := epoch(q.now())
		r, e = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.phase','health_checking','$.health_check',json(?)),updated_at=? WHERE id=? AND kind='deploy' AND state='running' AND owner IS NULL AND resource_key='readiness:'||id AND json_extract(result,'$.run_id')=? AND json_extract(payload,'$.executor_id')=?`, string(res), now, id, run, executor)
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
		r, e = tx.ExecContext(ctx, `UPDATE executor_run_history SET diagnostics=json_set(coalesce(diagnostics,'{}'),'$.health_check',json(?)) WHERE id=? AND executor_id=? AND status='health_checking'`, string(res), run, executor)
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
