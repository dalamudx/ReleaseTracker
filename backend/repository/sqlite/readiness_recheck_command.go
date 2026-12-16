package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
)

// A run has one submitted deployment. A failed recheck is never the source of a new check.
const recheckDeployment = ` FROM deployment_observations o JOIN tasks t ON t.id=o.task_id
 JOIN executor_run_history r ON r.id=o.run_id AND r.executor_id=o.executor_id
 WHERE o.run_id=? AND o.executor_id=? AND t.kind='deploy' AND t.id<=?
 AND json_extract(t.payload,'$.executor_id')=o.executor_id AND json_extract(t.result,'$.run_id')=o.run_id
 AND json_extract(t.result,'$.mutation_complete')=1 AND o.state IN ('completed','blocked') AND o.outcome!='healthy'`

// RecheckReadiness schedules observation of a specific previous run; it never calls the runtime.
func (q *Queue) RecheckReadiness(ctx context.Context, token string, task int64) (taskmgmt.Receipt, error) {
	var receipt taskmgmt.Receipt
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
			return e
		}
		var kind string
		var run, executor sql.NullInt64
		var state, outcome, profile sql.NullString
		e := tx.QueryRowContext(ctx, `SELECT t.kind,o.run_id,o.executor_id,o.state,o.outcome,CASE WHEN ex.id IS NOT NULL THEN coalesce(ex.health_check,'{}') END FROM tasks t LEFT JOIN deployment_observations o ON o.task_id=t.id LEFT JOIN executors ex ON ex.id=o.executor_id WHERE t.id=?`, task).Scan(&kind, &run, &executor, &state, &outcome, &profile)
		if errors.Is(e, sql.ErrNoRows) {
			return taskmgmt.ErrReadinessUnavailable
		}
		if e != nil {
			return e
		}
		if kind != "deploy" && kind != "recover" {
			return taskmgmt.ErrReadinessUnavailable
		}
		if !run.Valid || !executor.Valid || (state.String != "completed" && state.String != "blocked") || !outcome.Valid || outcome.String == "healthy" {
			return taskmgmt.ErrReadinessRecheck
		}
		if !profile.Valid {
			return taskmgmt.ErrReadinessExecutor
		}
		var original int64
		e = tx.QueryRowContext(ctx, `SELECT t.id`+recheckDeployment+` AND t.state IN ('failed','needs_attention')`, run.Int64, executor.Int64, task).Scan(&original)
		if errors.Is(e, sql.ErrNoRows) {
			return taskmgmt.ErrReadinessRecheck
		}
		if e != nil {
			return e
		}
		snap, e := readExecutorSnapshot(ctx, tx, executor.Int64, true, true)
		if e != nil {
			return e
		}
		raw, e := materialJSON(&profile.String)
		if e != nil {
			return e
		}
		ref, _ := snap.Executor["target_ref"].(fields)
		health, e := readinessOnlySnapshot(ctx, tx, raw, str(ref["mode"]), false)
		if e != nil {
			return e
		}
		payload, e := json.Marshal(fields{"action": "readiness_recheck", "executor_id": executor.Int64, "config_identity": snap.Identity, "observation_task_id": original, "health_check": health})
		if e != nil {
			return e
		}
		key := fmt.Sprintf("readiness-recheck:%d", run.Int64)
		// Also join pre-upgrade requests whose payload still names an intermediate check.
		e = tx.QueryRowContext(ctx, `SELECT id,state FROM tasks WHERE kind='recover' AND dedupe_key=?
			AND json_extract(payload,'$.action')='readiness_recheck' AND json_extract(payload,'$.executor_id')=?
			AND state IN ('queued','retry_wait','running') ORDER BY id LIMIT 1`, key, executor.Int64).Scan(&receipt.ID, &receipt.State)
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		receipt.ID, e = enqueueTx(ctx, tx, EnqueueRequest{Kind: "recover", DedupeKey: key, Label: str(snap.Executor["name"]), Payload: payload, ResourceKey: snap.ResourceKey, TriggerMode: "manual", JoinRunning: true}, q.now())
		if e != nil {
			return e
		}
		return tx.QueryRowContext(ctx, `SELECT state FROM tasks WHERE id=?`, receipt.ID).Scan(&receipt.State)
	})
	if err != nil {
		if errors.Is(err, errSnapshotUnsupported) || errors.Is(err, errInventoryBackfill) {
			err = taskmgmt.ErrReadinessUnavailable
		}
		return taskmgmt.Receipt{}, err
	}
	return receipt, nil
}
