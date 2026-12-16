package sqlite

import (
	"context"
	"database/sql"
	"encoding/hex"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/google/uuid"
)

func captureEngineSnapshot(ctx context.Context, m deployenv.Material, ref fields) (fields, error) {
	snap, err := rt.CaptureEngineSnapshot(ctx, m, ref)
	if err != nil {
		return nil, err
	}
	if ref["mode"] == "docker_compose" {
		fp, err := m.Fingerprint()
		if err != nil {
			return nil, err
		}
		snap["connection_fingerprint"] = hex.EncodeToString(fp[:])
	}
	return snap, nil
}

// Establish the first Podman generation only in the transaction that saves the capture.
func (q *Queue) bindEngineSnapshot(ctx context.Context, tx *sql.Tx, executor int64, s deploymentSnapshot, snap fields) error {
	kind := str(s.Executor["deployment_environment_type"])
	ref := s.Executor["target_ref"].(fields)
	if kind == "podman" {
		var installation string
		if err := tx.QueryRowContext(ctx, `SELECT installation_id FROM managed_deployment_identity WHERE singleton=1`).Scan(&installation); err != nil {
			return err
		}
		ns, err := uuid.Parse(installation)
		if err != nil {
			return errManagedMissing
		}
		target, err := loadAdmissionTarget(ctx, tx, executor)
		if err != nil {
			return err
		}
		id := managedTargetID(ns, executor)
		if target != nil {
			id = target.ID
		}
		owner := map[string]string{"releasetracker.io/managed-by": installation, "releasetracker.io/target-id": id, "releasetracker.io/schema": "1"}
		if ref["mode"] == "docker_compose" {
			snap["podman_target_lineage"], err = bindPodmanCompose(ctx, tx, executor, ref, snap, owner, epoch(q.now()))
		} else {
			snap["podman_target_lineage"], err = bindPodmanWrite(ctx, tx, executor, snap, owner, epoch(q.now()))
		}
		if err != nil {
			return err
		}
	}
	if ref["mode"] == "docker_compose" {
		if recovery.ValidateEngineCompose(kind, ref, snap) != "" {
			return recovery.ErrReview
		}
		snap["config_identity"] = s.Identity
		return nil
	}
	if msg, err := recovery.EngineSnapshotValidation(kind, ref, snap); err != nil || msg != "" {
		return recovery.ErrReview
	}
	_, err := recovery.CapturedEngineImage(snap)
	return err
}
