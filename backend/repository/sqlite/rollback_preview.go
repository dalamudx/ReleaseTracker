package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
)

// PreviewKubeSnapshot may select the latest snapshot for display only. Submission still requires its explicit ID and fresh fingerprint.
func (q *Queue) PreviewKubeSnapshot(ctx context.Context, token string, executor int64, id *int64, include bool, read recovery.Read) (preview recovery.Preview, err error) {
	var before recoveryInputs
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
			return e
		}
		var runtime string
		var rawRef *string
		e := tx.QueryRowContext(ctx, `SELECT deployment_environment_type,target_ref FROM executors WHERE id=?`, executor).Scan(&runtime, &rawRef)
		if errors.Is(e, sql.ErrNoRows) {
			return taskmgmt.ErrExecutorMissing
		}
		if e != nil {
			return e
		}
		where := ` WHERE executor_id=?`
		args := []any{executor}
		if id != nil {
			where += ` AND id=?`
			args = append(args, *id)
		}
		e = tx.QueryRowContext(ctx, `SELECT id,image_at_capture FROM executor_snapshots`+where+` ORDER BY created_at DESC,id DESC LIMIT 1`, args...).Scan(&preview.ID, &preview.Image)
		if errors.Is(e, sql.ErrNoRows) {
			return taskmgmt.ErrSnapshotMissing
		}
		if e != nil {
			return e
		}
		message := ""
		if runtime == "docker" || runtime == "podman" {
			var snap fields
			snap, e = q.recoverySnapshot(ctx, tx.QueryRowContext, executor, preview.ID)
			if e == nil {
				ref, parseErr := materialJSON(rawRef)
				compose := ref["mode"] == "docker_compose"
				if parseErr != nil || !compose && ref["mode"] != "container" {
					return errSnapshotUnsupported
				}
				if compose {
					message = recovery.ValidateEngineCompose(runtime, ref, snap)
				} else if include && read != nil {
					message, e = recovery.EngineReviewMetadata(runtime, ref, snap)
				} else {
					message, e = recovery.EngineSnapshotValidation(runtime, ref, snap)
				}
				if runtime == "podman" && e == nil && message == "" {
					message, e = podmanSnapshotLineage(ctx, tx, executor, snap)
				}
			}
		} else {
			before, e = q.loadRecoveryInputs(ctx, tx, executor, preview.ID)
		}
		switch {
		case errors.Is(e, errLegacySnapshot):
			message = "snapshot integrity is not verified"
		case errors.Is(e, errSnapshotIntegrity):
			message = "Snapshot integrity verification failed"
			var detail snapshotIntegrityDetail
			if errors.As(e, &detail) {
				message = detail.Error()
			}
		case e != nil:
			return e
		case runtime == "portainer" && !recovery.SameStackTarget(before.executor.Executor["target_ref"].(fields), before.snapshot):
			message = "Snapshot does not match the selected standalone Stack."
		case runtime == "portainer" && !include:
			// Do not contact the runtime or present local metadata as a verified rollback plan.
			preview.Integrity = "verified"
			reason := "Request a configuration diff to verify the current Stack."
			preview.Validation = &reason
			return nil
		case runtime == "kubernetes" && objMode(before.executor.Executor["target_ref"]) == "helm_release":
			message = recovery.ValidateHelmSnapshot(before.executor.Executor["target_ref"].(fields), before.snapshot)
		case runtime == "kubernetes":
			message = recovery.ValidateKubeSnapshot(before.executor.Executor["target_ref"].(fields), before.snapshot)
		}
		preview.Integrity = "verified"
		preview.Valid = message == ""
		if !preview.Valid {
			preview.Integrity = "invalid"
			preview.Validation = &message
		}
		if (runtime == "docker" || runtime == "podman") && preview.Valid && include && read != nil {
			before, e = q.loadReviewInputs(ctx, tx, executor, preview.ID, runtime)
			return e
		}
		if (runtime == "docker" || runtime == "podman") && preview.Valid && include {
			// A local validation is not a comparison with the running container.
			unavailable := "Current recovery configuration could not be compared. Refresh and retry."
			preview.Valid, preview.Validation = false, &unavailable
		}
		return nil
	})
	if err != nil || !preview.Valid || !include {
		return
	}
	var comparison recovery.Comparison
	readErr := recovery.ErrReview
	if read != nil {
		comparison, readErr = read(ctx, before.material, before.executor.Executor["target_ref"].(fields), before.runtimeSnapshot())
	}
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
			return e
		}
		after, e := q.loadReviewInputs(ctx, tx, executor, preview.ID, str(before.executor.Executor["deployment_environment_type"]))
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(before, after) {
			return recovery.ErrReview
		}
		var diff recovery.Diff
		if readErr == nil {
			diff, readErr = after.review(q.JWTKey(), preview.ID, comparison)
		}
		if readErr != nil {
			message := "Current recovery configuration could not be compared. Refresh and retry."
			if errors.Is(readErr, recovery.ErrHelmRevision) {
				message = recovery.ErrHelmRevision.Error()
			}
			preview.Valid = false
			preview.Validation = &message
		} else {
			preview.Diff = &diff
		}
		return nil
	})
	if err != nil {
		return recovery.Preview{}, err
	}
	return
}
