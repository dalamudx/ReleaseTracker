package sqlite

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"reflect"
)

type RecoveryRead = recovery.Read
type RecoveryPreview = recovery.Preview
type RecoveryReceipt = recovery.Receipt
type recoveryInputs struct {
	executor         deploymentSnapshot
	material         runtimeconn.Material
	snapshot         fields
	image            *string
	podmanGeneration int64
	podmanMember     fields
	podmanMembers    []fields
	composePoint     fields
}

func (q *Queue) recoveryInputs(ctx context.Context, tx *sql.Tx, token string, executor, id int64) (v recoveryInputs, actor string, e error) {
	u, e := (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true)
	if e != nil {
		return v, "", e
	}
	v, e = q.loadRecoveryInputs(ctx, tx, executor, id)
	return v, u.Username, e
}
func (q *Queue) loadRecoveryInputs(ctx context.Context, tx *sql.Tx, executor, id int64) (v recoveryInputs, e error) {
	var kind string
	if e = tx.QueryRowContext(ctx, `SELECT runtime_type FROM executors WHERE id=?`, executor).Scan(&kind); e != nil {
		return v, e
	}
	if kind == "kubernetes" || kind == "portainer" {
		return q.loadReviewInputs(ctx, tx, executor, id, kind)
	}
	if kind != "docker" && kind != "podman" {
		return v, errSnapshotUnsupported
	}
	v, e = q.loadReviewInputs(ctx, tx, executor, id, kind)
	if e != nil {
		return v, e
	}
	ref := v.executor.Executor["target_ref"].(fields)
	if ref["mode"] == "docker_compose" {
		if v.executor.Connection["enabled"] != true || recovery.ValidateEngineCompose(kind, ref, v.snapshot) != "" {
			return v, recovery.ErrReview
		}
		// Only the originating deployment can supply the IDs this snapshot may replace.
		var task, run int64
		if e = tx.QueryRowContext(ctx, `SELECT t.id,s.executor_run_id FROM executor_snapshots s JOIN tasks t ON json_extract(t.result,'$.run_id')=s.executor_run_id AND json_extract(t.result,'$.snapshot_id')=s.id WHERE s.id=? AND s.executor_id=? AND s.trigger='pre_update' AND t.kind='deploy' AND json_extract(t.payload,'$.executor_id')=s.executor_id`, id, executor).Scan(&task, &run); e != nil {
			return v, e
		}
		v.composePoint, _, e = q.composeObservationPoint(ctx, tx, task, executor, run)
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
	base, e := storedExecutorSnapshot(ctx, tx, executor, true)
	if e != nil {
		return v, e
	}
	v.executor.Identity = base.Identity
	v.executor.ResourceKey = base.ResourceKey
	return v, nil
}

func (q *Queue) loadReviewInputs(ctx context.Context, tx *sql.Tx, executor, id int64, kind string) (v recoveryInputs, e error) {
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
	if v.executor.Executor["runtime_type"] != kind || kind == "kubernetes" && mode != "kubernetes_workload" && mode != "helm_release" || kind == "portainer" && (mode != "portainer_stack" || v.executor.Connection["enabled"] != true) {
		return v, errSnapshotUnsupported
	}
	v.snapshot, e = q.recoverySnapshot(ctx, tx.QueryRowContext, executor, id)
	if e != nil {
		return v, e
	}
	if kind == "portainer" && v.snapshot["stack_type"] == "standalone_replica" {
		delete(v.snapshot, "replica_receipt") // Only the originating task can identify the current member.
		var sub string
		err := tx.QueryRowContext(ctx, `SELECT json_extract(t.payload,'$.stack_submission') FROM tasks t JOIN executor_snapshots s ON s.executor_run_id=json_extract(t.result,'$.run_id') WHERE s.id=? AND s.executor_id=? AND json_extract(t.result,'$.snapshot_id')=s.id AND json_extract(t.payload,'$.executor_id')=s.executor_id AND json_extract(t.payload,'$.config_identity')=? AND t.kind='deploy' AND json_type(t.payload,'$.stack_submission.replica_intent')='object'`, id, executor, v.executor.Identity).Scan(&sub)
		if err == nil {
			v.snapshot["replica_receipt"], e = materialJSON(&sub)
			if e != nil {
				return v, e
			}
		} else if err != sql.ErrNoRows {
			return v, err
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
	v.material, e = q.runtimeMaterial(ctx, tx.QueryRowContext, v.executor.Executor["runtime_connection_id"].(int64))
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
	comparison, e := read(ctx, before.material, before.executor.Executor["target_ref"].(fields), before.snapshot)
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
		d, e := v.review([]byte(q.jwtSecret), id, comparison)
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
