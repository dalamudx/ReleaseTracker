package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
)

// PreviewKubeSnapshot may select the latest snapshot for display only. Submission still requires its explicit ID and fresh fingerprint.
func (q *Queue) PreviewKubeSnapshot(ctx context.Context, token string, executor int64, id *int64, include bool, read recovery.Read) (preview recovery.Preview, err error) {
	var before recoveryInputs
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true); e != nil {
			return e
		}
		var runtime string
		e := tx.QueryRowContext(ctx, `SELECT runtime_type FROM executors WHERE id=?`, executor).Scan(&runtime)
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
		if runtime == "docker" || runtime == "podman" {
			// Integrity failures are displayable without a native runtime review. A valid checksum alone cannot authorize recovery.
			_, e = q.recoverySnapshot(ctx, tx.QueryRowContext, executor, preview.ID)
			if e == nil {
				return errSnapshotUnsupported
			}
		} else {
			before, e = q.loadRecoveryInputs(ctx, tx, executor, preview.ID)
		}
		message := ""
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
		default:
			message = recovery.ValidateKubeSnapshot(before.executor.Executor["target_ref"].(fields), before.snapshot)
		}
		preview.Integrity = "verified"
		preview.Valid = message == ""
		if !preview.Valid {
			preview.Integrity = "invalid"
			preview.Validation = &message
		}
		return nil
	})
	if err != nil || !preview.Valid || !include {
		return
	}
	var comparison recovery.Comparison
	readErr := recovery.ErrReview
	if read != nil {
		comparison, readErr = read(ctx, before.material, before.executor.Executor["target_ref"].(fields), before.snapshot)
	}
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		after, _, e := q.recoveryInputs(ctx, tx, token, executor, preview.ID)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(before, after) {
			return recovery.ErrReview
		}
		var diff recovery.Diff
		if readErr == nil {
			diff, readErr = after.review([]byte(q.jwtSecret), preview.ID, comparison)
		}
		if readErr != nil {
			message := "Current recovery configuration could not be compared. Refresh and retry."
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
