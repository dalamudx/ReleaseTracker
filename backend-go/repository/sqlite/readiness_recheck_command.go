package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
)

// RecheckReadiness schedules observation of a specific previous run; it never calls the runtime.
func (q *Queue) RecheckReadiness(ctx context.Context, token string, task int64) (taskmgmt.Receipt, error) {
	var receipt taskmgmt.Receipt
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true); e != nil {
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
		payload, e := json.Marshal(fields{"action": "readiness_recheck", "executor_id": executor.Int64, "config_identity": snap.Identity, "observation_task_id": task, "health_check": health})
		if e != nil {
			return e
		}
		receipt.ID, e = enqueueTx(ctx, tx, EnqueueRequest{Kind: "recover", DedupeKey: fmt.Sprintf("readiness-recheck:%d", run.Int64), Label: str(snap.Executor["name"]), Payload: payload, ResourceKey: snap.ResourceKey, TriggerMode: "manual", JoinRunning: true}, q.now())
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
