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

// RunExecutor freezes current authorized targets and enqueues only; it never contacts a runtime.
func (q *Queue) RunExecutor(ctx context.Context, token string, executor int64) (taskmgmt.Receipt, error) {
	var receipt taskmgmt.Receipt
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
			return e
		}
		var enabled bool
		var healthJSON string
		e := tx.QueryRowContext(ctx, `SELECT enabled,COALESCE(health_check,'{}') FROM executors WHERE id=?`, executor).Scan(&enabled, &healthJSON)
		if errors.Is(e, sql.ErrNoRows) {
			return taskmgmt.ErrExecutorMissing
		}
		if e != nil {
			return e
		}
		if !enabled {
			return taskmgmt.ErrExecutorDisabled
		}
		targets, policy, e := manualDeploymentTargets(ctx, tx, executor)
		if e != nil {
			return e
		}
		s, e := readExecutorSnapshot(ctx, tx, executor, true, true)
		if e != nil {
			return e
		}
		health, e := objectField(fields{"health": healthJSON}, "health")
		if e != nil {
			return e
		}
		ref, _ := s.Executor["target_ref"].(fields)
		s.Health, e = readinessOnlySnapshot(ctx, tx, health, str(ref["mode"]), false)
		if e != nil {
			return e
		}
		payload, e := json.Marshal(fields{"selection_revision": selectionRulesVersion, "executor_id": executor, "manual": true, "auto_update_policy": s.Executor["auto_update_policy"], "policy_bindings": policy, "config_identity": s.Identity, "desired_revision": nil, "targets": targets, "health_check": s.Health})
		if e != nil {
			return e
		}
		zero := 0
		receipt.ID, e = enqueueTx(ctx, tx, EnqueueRequest{Kind: "deploy", ResourceKey: s.ResourceKey, DedupeKey: fmt.Sprintf("deploy:%d", executor), Label: str(s.Executor["name"]), Payload: payload, TriggerMode: "manual", MaxRetries: &zero, JoinRunning: true}, q.now())
		if e != nil {
			return e
		}
		if e = q.yieldAutomaticDeployment(ctx, tx, executor, payload, q.now()); e != nil {
			return e
		}
		return tx.QueryRowContext(ctx, `SELECT state FROM tasks WHERE id=?`, receipt.ID).Scan(&receipt.State)
	})
	if err != nil {
		if errors.Is(err, errSnapshotUnsupported) || errors.Is(err, errInventoryBackfill) || errors.Is(err, errSSHOwner) {
			err = taskmgmt.ErrRunUnavailable
		}
		return taskmgmt.Receipt{}, err
	}
	return receipt, nil
}
