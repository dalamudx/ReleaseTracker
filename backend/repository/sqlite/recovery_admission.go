package sqlite

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"maps"
	"reflect"
)

// Bindings belong to the executor, not the stored snapshot signed by the review.
func (v recoveryInputs) runtimeSnapshot() fields {
	if v.snapshot["mode"] != "kubernetes_workload" {
		return v.snapshot
	}
	snap := maps.Clone(v.snapshot)
	snap["bound_services"] = v.executor.Executor["service_bindings"]
	return snap
}

func (v recoveryInputs) review(key []byte, id int64, c recovery.Comparison) (recovery.Diff, error) {
	if v.material.Kind == "podman" {
		if v.snapshot["mode"] == "docker_compose" {
			if !c.MatchesPodmanGroup(v.podmanMembers) {
				return recovery.Diff{}, recovery.ErrReview
			}
		} else if !c.MatchesPodmanMember(str(v.podmanMember["container_id"])) {
			return recovery.Diff{}, recovery.ErrReview
		}
	}
	ex := maps.Clone(v.executor.Executor)
	ex["health_check"] = v.executor.Health
	return c.Review(key, ex, v.executor.Connection, v.snapshot, id)
}

// VerifyClaimedKubeRollback is a read-only admission check, not a mutation receipt. It never refreshes a queued task's authority or promotes unreviewed legacy requests.
func (q *Queue) VerifyClaimedKubeRollback(ctx context.Context, c Claim, read recovery.Read) error {
	if read == nil {
		return recovery.ErrReview
	}
	return q.admitKubeRollback(ctx, c, func(ctx context.Context, v recoveryInputs) (recovery.Comparison, error) {
		return read(ctx, v.material, v.executor.Executor["target_ref"].(fields), v.snapshot)
	}, nil)
}
func (q *Queue) admitKubeRollback(ctx context.Context, c Claim, read func(context.Context, recoveryInputs) (recovery.Comparison, error), checkpoint func(*sql.Tx, recoveryInputs, int64) error) error {
	if read == nil || c.Kind != "recover" {
		return recovery.ErrReview
	}
	claimed := string(c.Payload)
	p, e := materialJSON(&claimed)
	if e != nil {
		return errPayloadChanged
	}
	num := func(k string) int64 { n, _ := p[k].(json.Number); id, _ := n.Int64(); return id }
	id, executor := num("snapshot_id"), num("executor_id")
	finger := str(p["review_fingerprint"])
	if p["action"] != "rollback" || !configDigest.MatchString(finger) || id <= 0 || executor <= 0 {
		return recovery.ErrReview
	}
	load := func(tx *sql.Tx) (v recoveryInputs, e error) {
		var raw string
		e = tx.QueryRowContext(ctx, `SELECT payload FROM tasks WHERE kind='recover' AND coalesce(json_extract(result,'$.mutation_started'),0)=0 AND `+owned, c.ID, c.Owner, epoch(q.now())).Scan(&raw)
		if errors.Is(e, sql.ErrNoRows) {
			return v, errLeaseLost
		}
		if e != nil {
			return v, e
		}
		stored, e := materialJSON(&raw)
		if e != nil || !reflect.DeepEqual(p, stored) {
			return v, errPayloadChanged
		}
		v, e = q.loadRecoveryInputs(ctx, tx, executor, id)
		if e == nil && p["config_identity"] != v.executor.Identity {
			e = recovery.ErrReview
		}
		return v, e
	}
	var before recoveryInputs
	e = q.transaction(ctx, func(tx *sql.Tx) error { var e error; before, e = load(tx); return e })
	if e != nil {
		return e
	}
	input := before
	input.snapshot, e = recovery.ScopedSnapshot(before.runtimeSnapshot(), str(p["recovery_scope"]))
	if e != nil {
		return e
	}
	comp, e := read(ctx, input)
	if e != nil {
		return e
	}
	return q.transaction(ctx, func(tx *sql.Tx) error {
		after, e := load(tx)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(before, after) {
			return recovery.ErrReview
		}
		d, e := after.review(q.JWTKey(), id, comp)

		if e != nil || d.Fingerprint == nil || !hmac.Equal([]byte(finger), []byte(*d.Fingerprint)) {
			return recovery.ErrReview
		}
		if checkpoint != nil {
			return checkpoint(tx, after, id)
		}
		return nil
	})
}
