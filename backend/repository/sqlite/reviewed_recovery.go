package sqlite

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"reflect"
)

type RecoveryRead = recovery.Read
type RecoveryPreview = recovery.Preview
type RecoveryReceipt = recovery.Receipt
type recoveryInputs struct {
	executor         deploymentSnapshot
	material         deployenv.Material
	snapshot         fields
	image            *string
	podmanGeneration int64
	podmanMember     fields
	podmanMembers    []fields
	composePoint     fields
}

func (q *Queue) recoveryInputs(ctx context.Context, tx *sql.Tx, token string, executor, id int64) (v recoveryInputs, actor string, e error) {
	u, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true)
	if e != nil {
		return v, "", e
	}
	v, e = q.loadRecoveryInputs(ctx, tx, executor, id)
	return v, u.Username, e
}
func (q *Queue) loadRecoveryInputs(ctx context.Context, tx *sql.Tx, executor, id int64) (v recoveryInputs, e error) {
	var kind string
	if e = tx.QueryRowContext(ctx, `SELECT deployment_environment_type FROM executors WHERE id=?`, executor).Scan(&kind); e != nil {
		return v, e
	}
	if kind == "kubernetes" || kind == "portainer" || kind == "ssh" {
		return q.loadReviewInputs(ctx, tx, executor, id, kind)
	}
	if kind != "docker" && kind != "podman" {
		return v, errSnapshotUnsupported
	}
	v, e = q.loadReviewInputs(ctx, tx, executor, id, kind)
	if e != nil {
		return v, e
	}
	base, e := storedExecutorSnapshot(ctx, tx, executor, true)
	if e != nil {
		return v, e
	}
	v.executor.Identity = base.Identity
	v.executor.ResourceKey = base.ResourceKey
	ref := v.executor.Executor["target_ref"].(fields)
	if ref["mode"] == "docker_compose" {
		if v.executor.Connection["enabled"] != true || recovery.ValidateEngineCompose(kind, ref, v.snapshot) != "" {
			return v, recovery.ErrReview
		}
		v.composePoint, e = q.composeRecoveryPoint(ctx, tx, executor, id, v)
		if e != nil {
			return v, e
		}
	} else {
		if msg, err := recovery.EngineReviewMetadata(kind, ref, v.snapshot); err != nil || msg != "" || v.executor.Connection["enabled"] != true {
			return v, recovery.ErrReview
		}
		if _, e = recovery.CapturedEngineImage(v.snapshot); e != nil {
			return v, e
		}
	}
	return v, nil
}

func (q *Queue) loadReviewInputs(ctx context.Context, tx *sql.Tx, executor, id int64, kind string) (v recoveryInputs, e error) {
	if kind == "ssh" {
		return q.loadSSHHistoryInputs(ctx, tx, executor, id)
	}
	if executor <= 0 || id <= 0 {
		return v, recovery.ErrReview
	}
	switch kind {
	case "docker", "podman":
		v.executor, e = q.engineReviewInputs(ctx, tx, executor, kind)
	case "kubernetes", "portainer":
		v.executor, e = storedExecutorSnapshot(ctx, tx, executor, true)
	default:
		return v, errSnapshotUnsupported
	}
	if e != nil {
		return v, e
	}
	mode := objMode(v.executor.Executor["target_ref"])
	if v.executor.Connection["enabled"] != true || v.executor.Executor["deployment_environment_type"] != kind || kind == "kubernetes" && mode != "kubernetes_workload" && mode != "helm_release" || kind == "portainer" && mode != "portainer_stack" {
		return v, errSnapshotUnsupported
	}
	v.snapshot, e = q.recoverySnapshot(ctx, tx.QueryRowContext, executor, id)
	if e != nil {
		return v, e
	}
	if kind == "portainer" && v.snapshot["stack_type"] == "standalone_replica" {
		if e = q.bindPortainerRecovery(ctx, tx, executor, id, &v); e != nil {
			return v, e
		}
	}

	if kind == "podman" {
		message, err := podmanSnapshotLineage(ctx, tx, executor, v.snapshot)
		if err != nil {
			return v, err
		}
		if message != "" {
			return v, recovery.ErrReview
		}
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT generation,members FROM podman_target_lineages WHERE executor_id=? AND mode=?`, executor, mode).Scan(&v.podmanGeneration, &raw); err != nil {
			return v, err
		}
		if err := json.Unmarshal([]byte(raw), &v.podmanMembers); err != nil || len(v.podmanMembers) == 0 {
			return v, recovery.ErrReview
		}
		for _, member := range v.podmanMembers {
			if !configDigest.MatchString(str(member["container_id"])) {
				return v, recovery.ErrReview
			}
		}
		if mode == "container" {
			if len(v.podmanMembers) != 1 {
				return v, recovery.ErrReview
			}
			v.podmanMember = v.podmanMembers[0]
		}
	}
	if e = tx.QueryRowContext(ctx, `SELECT image_at_capture FROM executor_snapshots WHERE id=? AND executor_id=?`, id, executor).Scan(&v.image); e != nil {
		return v, e
	}
	v.material, e = q.runtimeMaterial(ctx, tx.QueryRowContext, v.executor.Executor["deployment_environment_id"].(int64))
	return v, e
}
func objMode(v any) string { m, _ := v.(fields); return str(m["mode"]) }

// Re-read both authorization and inputs after remote I/O; enqueue and receipt lookup share that final transaction. A later worker must still validate the review before mutation.
func (q *Queue) reviewRecovery(ctx context.Context, token string, executor, id int64, expected *string, read RecoveryRead) (RecoveryPreview, RecoveryReceipt, error) {
	var before recoveryInputs
	var preview RecoveryPreview
	var receipt RecoveryReceipt
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var e error
		before, _, e = q.recoveryInputs(ctx, tx, token, executor, id)
		return e
	})
	if err != nil {
		return preview, receipt, err
	}
	if read == nil || expected != nil && !configDigest.MatchString(*expected) {
		return preview, receipt, recovery.ErrReview
	}
	comparison, e := read(ctx, before.material, before.executor.Executor["target_ref"].(fields), before.runtimeSnapshot())
	if e != nil {
		return preview, receipt, e
	}
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		v, actor, e := q.recoveryInputs(ctx, tx, token, executor, id)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(before, v) {
			return recovery.ErrReview
		}
		d, e := v.review(q.JWTKey(), id, comparison)
		if e != nil {
			return e
		}
		preview = RecoveryPreview{ID: id, Image: v.image, Integrity: "verified", Valid: true, Diff: &d}
		if expected == nil {
			return nil
		}
		if d.Fingerprint == nil || !hmac.Equal([]byte(*expected), []byte(*d.Fingerprint)) {
			return recovery.ErrReview
		}
		payload := fields{"executor_id": executor, "snapshot_id": id, "action": "rollback", "actor": actor, "config_identity": v.executor.Identity, "review_fingerprint": *d.Fingerprint}
		if v.snapshot["recovery_scope"] == "workload_spec" && d.Scope == "container_images" {
			payload["recovery_scope"] = d.Scope
		}
		raw, e := legacyjson.Sorted(payload, true)
		if e != nil {
			return e
		}
		sum := sha256.Sum256([]byte(raw))
		receipt.ID, e = enqueueTx(ctx, tx, EnqueueRequest{Kind: "recover", TriggerMode: "manual", ResourceKey: v.executor.ResourceKey, DedupeKey: "recover:" + hex.EncodeToString(sum[:]), Label: str(v.executor.Executor["name"]), Payload: json.RawMessage(raw), JoinRunning: true}, q.now())
		if e != nil {
			return e
		}
		return tx.QueryRowContext(ctx, `SELECT state FROM tasks WHERE id=?`, receipt.ID).Scan(&receipt.State)
	})
	if err != nil {
		return RecoveryPreview{}, RecoveryReceipt{}, err
	}
	return preview, receipt, nil
}
func (q *Queue) PreviewKubeRollback(ctx context.Context, token string, executor, id int64, read RecoveryRead) (RecoveryPreview, error) {
	p, _, e := q.reviewRecovery(ctx, token, executor, id, nil, read)
	return p, e
}
func (q *Queue) SubmitKubeRollback(ctx context.Context, token string, executor, id int64, expected string, read RecoveryRead) (RecoveryReceipt, error) {
	_, r, e := q.reviewRecovery(ctx, token, executor, id, &expected, read)
	return r, e
}
