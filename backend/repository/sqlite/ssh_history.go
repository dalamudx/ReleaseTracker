package sqlite

import (
	"context"
	"database/sql"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
)

func (q *Queue) captureSSHSnapshot(ctx context.Context, executor int64, m runtimeconn.Material, ref fields) (fields, error) {
	load := func() (host sshOwnerInputs, err error) {
		err = q.transaction(ctx, func(tx *sql.Tx) error {
			var e error
			host, e = q.sshOwnerInputs(ctx, tx, executor)
			stripDiscoveredServices(host.ref)
			return e
		})
		return
	}
	before, e := load()
	if e != nil {
		return nil, e
	}
	if !reflect.DeepEqual(m, before.target) || !sameBindingJSON(ref, before.ref) {
		return nil, errSSHOwner
	}
	var names []string
	for _, b := range before.bindings {
		names = append(names, b.service)
	}
	snap, e := sshruntime.CaptureHistorySnapshot(ctx, m, before.jump, ref, before.owner, names)
	if e != nil {
		return nil, e
	}
	after, e := load()
	if e != nil || !reflect.DeepEqual(before, after) {
		return nil, errSSHOwner
	}
	return snap, nil
}

func (q *Queue) insertSSHHistorySnapshot(ctx context.Context, tx *sql.Tx, executor, run int64, trigger, date string, snap fields) (int64, error) {
	locked := trigger == "pre_rollback"
	if !(locked && run > 0 || trigger == "manual" && run == 0) {
		return 0, errWriteBlocked
	}
	host, e := q.sshOwnerInputs(ctx, tx, executor)
	if e != nil {
		return 0, e
	}
	if !sshHistoryMatches(host, snap) || locked != validSSHPointLock(host.owner, snap) {
		return 0, errSSHOwner
	}
	wire, sum, e := q.encodeSSHRecoverySnapshot(snap)
	if e != nil {
		return 0, e
	}
	r, e := tx.ExecContext(ctx, `INSERT INTO executor_snapshots(executor_id,executor_run_id,trigger,snapshot_data,locked,created_at,updated_at,snapshot_format_version,snapshot_size_bytes,snapshot_sha256) VALUES(?,NULLIF(?,0),?,?,?,?,?,1,?,?)`, executor, run, trigger, string(wire), locked, date, date, len(wire), sum)
	if e != nil {
		return 0, e
	}
	return r.LastInsertId()
}

func sshHistoryMatches(host sshOwnerInputs, snap fields) bool {
	if !sameBindingJSON(snap["connection_id"], host.target.ID) || !sameBindingJSON(snap["connection_identity"], host.target.SSHSnapshotIdentity()) || str(snap["host_key"]) == "" || snap["host_key"] != host.target.Config["host_key"] || snap["runtime_key"] != host.owner.RuntimeKey || snap["lock_path"] != host.owner.LockPath() || !sshruntime.MatchesHistoryTarget(host.ref, snap) {
		return false
	}
	images, _ := snap["previous_images"].(fields)
	bound := map[string]bool{}
	for _, b := range host.bindings {
		bound[b.service] = true
	}
	for name, image := range images {
		if !bound[name] || str(image) == "" {
			return false
		}
	}
	return len(images) != 0
}

func (q *Queue) loadSSHHistoryInputs(ctx context.Context, tx *sql.Tx, executor, id int64) (v recoveryInputs, e error) {
	v.executor, e = readExecutorSnapshot(ctx, tx, executor, true, true)
	if e != nil {
		return v, e
	}
	// Only the in-flight rollback of this exact snapshot may recheck its own locked safety point.
	var safety int64
	var trigger string
	e = tx.QueryRowContext(ctx, `SELECT s.trigger,s.image_at_capture,COALESCE((SELECT b.id FROM executor_snapshot_claims c
		JOIN executor_snapshots b ON b.executor_id=c.executor_id AND b.executor_run_id=c.executor_run_id AND b.trigger='pre_rollback' AND b.locked=1
		JOIN tasks t ON t.kind='recover' AND t.state='running' AND json_extract(t.payload,'$.action')='rollback' AND json_extract(t.result,'$.pre_rollback_snapshot_id')=b.id AND json_extract(t.result,'$.run_id')=c.executor_run_id AND json_extract(t.payload,'$.snapshot_id')=s.id
		WHERE c.executor_id=s.executor_id AND c.snapshot_id=s.id),0)
		FROM executor_snapshots s WHERE s.executor_id=? AND s.id=? AND s.locked=0 AND s.trigger IN ('manual','pre_update','pre_rollback')`, executor, id).Scan(&trigger, &v.image, &safety)
	if e == sql.ErrNoRows {
		return v, recovery.ErrReview
	}
	if e != nil {
		return v, e
	}
	host, e := q.sshOwnerForSnapshot(ctx, tx, executor, safety)
	if e != nil {
		return v, e
	}
	v.snapshot, e = q.verifiedSnapshot(ctx, tx.QueryRowContext, executor, id, true)
	if e != nil {
		return v, e
	}
	if trigger == "pre_update" && v.snapshot["native_baseline"] == nil {
		// Earlier deployments stored native IDs only on the originating task.
		var raw string
		e = tx.QueryRowContext(ctx, `SELECT json_extract(t.payload,'$.readiness_baseline') FROM tasks t JOIN executor_snapshots s ON s.id=json_extract(t.result,'$.snapshot_id') AND s.executor_run_id=json_extract(t.result,'$.run_id') WHERE s.id=? AND t.kind='deploy' AND json_extract(t.payload,'$.executor_id')=s.executor_id AND t.resource_key=?`, id, v.executor.ResourceKey).Scan(&raw)
		if e != nil {
			return v, recovery.ErrReview
		}
		v.snapshot["native_baseline"], e = materialJSON(&raw)
		if e != nil {
			return v, recovery.ErrReview
		}
		v.snapshot["runtime_key"] = host.owner.RuntimeKey
	}
	if !sshHistoryMatches(host, v.snapshot) {
		return v, recovery.ErrReview
	}
	v.material = host.target
	v.material.SSHJump = host.jump
	if safety != 0 {
		base, err := q.verifiedSnapshot(ctx, tx.QueryRowContext, executor, safety, true)
		if err != nil || sshHistoryUID(v, base) == "" {
			return v, errWriteBlocked
		}
	}
	return v, nil
}

func sshHistoryUID(v recoveryInputs, base fields) string {
	for _, key := range []string{"connection_id", "connection_identity", "host_key", "runtime_key", "target", "lock_path"} {
		if !sameBindingJSON(base[key], v.snapshot[key]) {
			return ""
		}
	}
	previous, _ := v.snapshot["previous_images"].(fields)
	current, _ := base["previous_images"].(fields)
	if len(current) == 0 || len(previous) != len(current) || !configDigest.MatchString(str(base["plan_id"])) {
		return ""
	}
	for name := range previous {
		if str(current[name]) == "" {
			return ""
		}
	}
	uid, _ := admissionHash([]any{"ssh", base["runtime_key"], base["lock_path"]})
	return uid
}

func (q *Queue) unlockSSHHistorySafety(ctx context.Context, tx *sql.Tx, task, executor, run int64, date string) error {
	r, e := tx.ExecContext(ctx, `UPDATE executor_snapshots SET locked=0,updated_at=? WHERE executor_id=? AND executor_run_id=? AND trigger='pre_rollback' AND locked=1 AND id=(SELECT json_extract(result,'$.pre_rollback_snapshot_id') FROM tasks WHERE id=? AND state='succeeded' AND kind='recover' AND json_extract(result,'$.run_id')=?)`, date, executor, run, task, run)
	if e != nil {
		return e
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return errWriteBlocked
	}
	return nil
}
