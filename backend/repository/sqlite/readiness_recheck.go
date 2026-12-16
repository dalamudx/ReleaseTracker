package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const recheckPending = `{"outcome":"pending","services":[],"elapsed_seconds":0,"strategy":"runtime_native","performed":true}`

// BeginReadinessRecheck transfers a claimed operator recheck to the observer. It has no adapter or mutation callback.
func (q *Queue) BeginReadinessRecheck(ctx context.Context, c Claim) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		now := epoch(q.now())
		var executor, run, requested, parent int64
		var conf, verification, final, scope, payload, mode string
		err := tx.QueryRowContext(ctx, `SELECT o.executor_id,o.run_id,o.task_id,t.payload
			FROM tasks t JOIN deployment_observations o ON o.task_id=json_extract(t.payload,'$.observation_task_id') JOIN tasks p ON p.id=o.task_id
			WHERE t.id=? AND t.owner=? AND t.lease_until>? AND t.state='running' AND t.kind='recover' AND t.result IS NULL
			AND json_extract(t.payload,'$.action')='readiness_recheck' AND t.dedupe_key='readiness-recheck:'||o.run_id
			AND json_extract(t.payload,'$.executor_id')=o.executor_id AND o.task_id<t.id AND o.state IN ('completed','blocked') AND o.outcome!='healthy'
			AND (p.kind='deploy' OR (p.kind='recover' AND json_extract(p.payload,'$.action')='readiness_recheck'))
			AND json_extract(p.payload,'$.executor_id')=o.executor_id AND json_extract(p.result,'$.run_id')=o.run_id
			AND json_extract(o.executor_config,'$.id')=o.executor_id`, c.ID, c.Owner, now).Scan(&executor, &run, &requested, &payload)
		if err == nil {
			// Queued requests from older versions can point to another check, never trust its copy of the target.
			err = tx.QueryRowContext(ctx, `SELECT o.task_id,o.executor_config,o.verification,o.finalization,o.resource_scope,
				coalesce(json_extract(o.executor_config,'$.target_ref.mode'),'')`+recheckDeployment+`
				AND t.state IN ('failed','needs_attention') AND json_extract(o.executor_config,'$.id')=o.executor_id`, run, executor, requested).Scan(&parent, &conf, &verification, &final, &scope, &mode)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return errWriteBlocked
		}
		if err != nil {
			return err
		}
		p, err := materialJSON(&payload)
		if err != nil {
			return err
		}
		profile, ok := p["health_check"].(fields)
		if !ok || len(p) != 5 {
			return errPayloadChanged
		}
		health, err := readinessOnlySnapshot(ctx, tx, profile, mode, true)
		if err != nil {
			return err
		}
		if !sameBindingJSON(health, profile) {
			return errPayloadChanged
		}
		b, err := json.Marshal(health)
		if err != nil {
			return err
		}
		snap, err := readExecutorSnapshot(ctx, tx, executor, true, true)
		if err != nil {
			return err
		}
		if snap.Identity != p["config_identity"] {
			return errPayloadChanged
		}
		// If the scopes disagree, keep the handoff and subsequent observation globally exclusive.
		key := snap.ResourceKey
		if key != "deployment-mutations:"+scope {
			key = "deployment-mutations"
			scope = "*"
		}
		r, err := tx.ExecContext(ctx, beginRecoveryAttemptSQL, now, key, c.ID, c.Owner, now, executor, executor, executor, executor)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n != 1 {
			return errWriteBlocked
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO task_attempts(task_id,attempt,owner,started_at,state) VALUES(?,1,?,?,'running')`, c.ID, c.Owner, now); err != nil {
			return err
		}
		if requested != parent {
			if _, err = tx.ExecContext(ctx, `UPDATE tasks SET payload=json_set(payload,'$.observation_task_id',?) WHERE id=?`, parent, c.ID); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE tasks SET resource_key='readiness:'||id,owner=NULL,lease_until=NULL,result=json_object('phase','health_checking','run_id',?,'health_check',json(?),'readiness_recheck',json('true')) WHERE id=?`, run, recheckPending, c.ID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at) VALUES(?,?,?,?,json_set(?,'$.health_check',json(?)),?,json_set(?,'$.recheck_of',?),?,?+json_extract(?,'$.readiness_timeout_seconds'),?)`, c.ID, run, executor, scope, conf, string(b), verification, final, parent, now, now, string(b), now); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.health_recheck',json(?)),updated_at=? WHERE id=?`, recheckPending, now, parent); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE executor_run_history SET diagnostics=json_set(coalesce(diagnostics,'{}'),'$.health_recheck',json(?)) WHERE id=?`, recheckPending, run)
		return err
	})
}
