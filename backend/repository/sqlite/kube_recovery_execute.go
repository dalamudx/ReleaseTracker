package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"maps"
	"reflect"
	"slices"
	"time"
)

// Both recovery adapters serialize their first mutation against active writers and readiness.
// Parameter 2 is the new write scope, not the possibly stale key on the queued task.
var beginRecoveryAttemptSQL = `UPDATE tasks SET attempts=1,updated_at=?,resource_key=? WHERE ` + owned + ` AND attempts=0 AND max_retries=0 AND approval_pending=0 AND kind='recover'
AND NOT EXISTS(SELECT 1 FROM task_attempts WHERE task_id=tasks.id)
AND NOT EXISTS(SELECT 1 FROM settings WHERE key='restore.review_required')
AND NOT EXISTS(SELECT 1 FROM executor_snapshot_claims WHERE executor_id=?)
AND NOT EXISTS(SELECT 1 FROM executor_run_history WHERE executor_id=? AND status IN ('queued','running','health_checking'))
AND NOT EXISTS(SELECT 1 FROM tasks a WHERE a.id!=tasks.id AND a.kind IN ('deploy','recover') AND ((a.state='running' AND a.owner IS NOT NULL) OR (a.state='needs_attention' AND coalesce(json_extract(a.result,'$.mutation_started'),a.attempts>0)=1 AND coalesce(json_extract(a.payload,'$.executor_id'),-1)!=?)) AND (json_extract(a.payload,'$.executor_id')=json_extract(tasks.payload,'$.executor_id') OR ` + mutationScopesConflict("a.resource_key", "?2") + `))
AND NOT EXISTS(SELECT 1 FROM deployment_observations o JOIN tasks t ON t.id=o.task_id WHERE (o.state IN ('waiting','finalizing') OR (o.state='blocked' AND t.state='needs_attention' AND o.executor_id!=?)) AND (o.executor_id=json_extract(tasks.payload,'$.executor_id') OR ` + mutationScopesConflict("'deployment-mutations:'||o.resource_scope", "?2") + `))`

// ExecuteClaimedKubeRecovery executes only the reviewed rollback action. The caller owns lease heartbeats; loss of ownership never permits a second write.
func (q *Queue) ExecuteClaimedKubeRecovery(ctx context.Context, c Claim, prepare recovery.Prepare) error {
	if prepare == nil {
		return recovery.ErrReview
	}
	return q.executeClaimedRecovery(ctx, c, func(ctx context.Context, v recoveryInputs) (recovery.Prepared, error) {
		if v.material.Kind == "podman" {
			return nil, recovery.ErrReview
		}
		ref := v.executor.Executor["target_ref"].(fields)
		if v.composePoint != nil {
			ref = maps.Clone(ref)
			ref["compose_receipt"] = v.composePoint
		}
		return prepare(ctx, v.material, ref, v.snapshot)
	})
}

func (q *Queue) ExecuteClaimedPodmanRecovery(ctx context.Context, c Claim, prepare func(context.Context, deployenv.Material, fields, fields, fields) (recovery.Prepared, error)) error {
	if prepare == nil {
		return recovery.ErrReview
	}
	return q.executeClaimedRecovery(ctx, c, func(ctx context.Context, v recoveryInputs) (recovery.Prepared, error) {
		if v.material.Kind != "podman" {
			return nil, recovery.ErrReview
		}
		ref := v.executor.Executor["target_ref"].(fields)
		if v.composePoint != nil {
			ref = maps.Clone(ref)
			ref["compose_receipt"] = v.composePoint
			return prepare(ctx, v.material, ref, v.snapshot, fields{"members": v.podmanMembers})
		}
		return prepare(ctx, v.material, ref, v.snapshot, v.podmanMember)
	})
}

func (q *Queue) executeClaimedRecovery(ctx context.Context, c Claim, prepare func(context.Context, recoveryInputs) (recovery.Prepared, error)) error {
	var op recovery.Prepared
	var run int64
	var cfg fields
	var admitted recoveryInputs
	var snapshotID int64
	defer func() {
		if op != nil {
			op.Close()
		}
	}()
	err := q.admitKubeRollback(ctx, c, func(ctx context.Context, v recoveryInputs) (recovery.Comparison, error) {
		var e error
		op, e = prepare(ctx, v)
		if e != nil || op == nil {
			if e == nil {
				e = recovery.ErrReview
			}
			return recovery.Comparison{}, e
		}
		return op.Comparison(), nil
	}, func(tx *sql.Tx, v recoveryInputs, id int64) error {
		admitted = v
		snapshotID = id
		cfg = v.executor.Executor
		var e error
		run, e = q.checkpointKubeRecovery(ctx, tx, c, v, id, op.Baseline())
		return e
	})
	if err != nil {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err = op.Submit(probe, func(now context.Context) error {
		return q.transaction(now, func(tx *sql.Tx) error {
			var one int
			if e := tx.QueryRowContext(now, `SELECT 1 FROM tasks WHERE `+owned+` AND json_type(result,'$.mutation_started')='true' AND json_extract(result,'$.run_id')=? AND NOT EXISTS(SELECT 1 FROM settings WHERE key='restore.review_required')`, c.ID, c.Owner, epoch(q.now()), run).Scan(&one); e != nil {
				return errLeaseLost
			}
			current, e := q.loadRecoveryInputs(now, tx, admitted.executor.Executor["id"].(int64), snapshotID)
			if e != nil {
				return e
			}
			if !reflect.DeepEqual(admitted, current) {
				return recovery.ErrReview
			}
			if staged, ok := op.(interface{ ReplicaCandidate() (int, string) }); ok {
				slot, id := staged.ReplicaCandidate()
				if slot == 0 && id == "" {
					return nil
				}
				singlePodman := admitted.material.Kind == "podman" && admitted.composePoint == nil && admitted.podmanMember != nil
				if !configDigest.MatchString(id) || !singlePodman && admitted.composePoint == nil && (admitted.material.Kind != "portainer" || admitted.snapshot["stack_type"] != "standalone_replica") {
					return errWriteBlocked
				}
				// Keep the create receipt before permitting the old replica to stop.
				sub, _ := admitted.snapshot["replica_receipt"].(fields)
				previous := stackCandidateIDs(sub)
				if singlePodman {
					previous = []string{str(admitted.podmanMember["container_id"])}
				}
				if point := admitted.composePoint; point != nil {
					previous = nil
					members, _ := point["members"].([]any)
					for _, raw := range members {
						member, _ := raw.(fields)
						previous = append(previous, str(member["candidate_id"]))
					}
				}
				if slot < 1 || slot > len(previous) || slices.Contains(previous, id) {
					return errWriteBlocked
				}
				var r sql.Result
				if len(previous) == 1 {
					r, e = tx.ExecContext(now, `UPDATE tasks SET result=json_set(result,'$.replica_candidate_id',?) WHERE id=? AND json_type(result,'$.replica_candidate_id') IS NULL`, id, c.ID)
				} else {
					r, e = tx.ExecContext(now, `UPDATE tasks SET result=json_set(result,'$.replica_candidate_ids',json_insert(coalesce(json_extract(result,'$.replica_candidate_ids'),'[]'),'$[#]',?)) WHERE id=? AND coalesce(json_array_length(result,'$.replica_candidate_ids'),0)=? AND NOT EXISTS(SELECT 1 FROM json_each(result,'$.replica_candidate_ids') WHERE value=?)`, id, c.ID, slot-1, id)
				}
				if e != nil {
					return e
				}
				if n, e := r.RowsAffected(); e != nil || n != 1 {
					return errWriteBlocked
				}
			}
			return nil
		})
	}); err == nil {
		for {
			var ready bool
			ready, err = op.Verify(probe, cfg)
			if err != nil || ready {
				break
			}
			select {
			case <-probe.Done():
				err = probe.Err()
			case <-time.After(time.Second):
			}
			if err != nil {
				break
			}
		}
	}
	var newID string
	if err == nil && admitted.composePoint == nil && (admitted.material.Kind == "docker" || admitted.material.Kind == "podman") {
		result, ok := op.(interface{ RestoredContainerID() string })
		if !ok || !configDigest.MatchString(result.RestoredContainerID()) {
			err = errWriteBlocked
		} else {
			newID = result.RestoredContainerID()
		}
	}
	if e := q.finishKubeRecovery(ctx, c, run, err == nil, admitted, snapshotID, newID, op); e != nil {
		return e
	}
	return err
}
func (q *Queue) checkpointKubeRecovery(ctx context.Context, tx *sql.Tx, c Claim, v recoveryInputs, id int64, base fields) (int64, error) {
	at := q.now()
	now := epoch(at)
	date := at.Local().Format("2006-01-02T15:04:05.999999")
	executor := v.executor.Executor["id"].(int64)
	ref := v.executor.Executor["target_ref"].(fields)
	var uid string
	switch v.material.Kind {
	case "docker":
		if v.composePoint != nil {
			if recovery.ValidateDockerCompose(ref, base) != "" || !reflect.DeepEqual(base["engine_identity"], v.snapshot["engine_identity"]) {
				return 0, errWriteBlocked
			}
			uid = "docker-compose:" + str(v.composePoint["engine_id"]) + ":" + str(ref["project"])
			break
		}
		msg, e := recovery.EngineSnapshotValidation("docker", ref, base)
		if e != nil || msg != "" || !reflect.DeepEqual(base["engine_identity"], v.snapshot["engine_identity"]) {
			return 0, errWriteBlocked
		}
		uid = str(base["container_id"])
		if !configDigest.MatchString(uid) {
			return 0, errWriteBlocked
		}
	case "podman":
		if v.composePoint != nil {
			base = maps.Clone(base)
			base["podman_target_lineage"] = v.currentPodmanBinding()
			if recovery.ValidateEngineCompose("podman", ref, base) != "" {
				return 0, errWriteBlocked
			}
			uid = "podman-compose:" + str(ref["project"])
			break
		}
		msg, e := recovery.EngineSnapshotValidation("podman", ref, base)
		uid = str(base["container_id"])
		if e != nil || msg != "" || uid != str(v.podmanMember["container_id"]) || !configDigest.MatchString(uid) {
			return 0, errWriteBlocked
		}
		saved, _ := v.snapshot["podman_target_lineage"].(fields)
		binding := maps.Clone(saved)
		binding["generation"] = v.podmanGeneration
		binding["members"] = []any{v.podmanMember}
		base = maps.Clone(base)
		base["podman_target_lineage"] = binding
	case "portainer":
		if !recovery.SameStackTarget(ref, base) || !recovery.SameStackTarget(ref, v.snapshot) {
			return 0, errWriteBlocked
		}
		current, _ := base["recovery_evidence"].(fields)
		saved, _ := v.snapshot["recovery_evidence"].(fields)
		uid = str(current["engine_id"])
		if uid != str(saved["engine_id"]) {
			return 0, errWriteBlocked
		}
	case "ssh":
		uid = sshHistoryUID(v, base)
	case "kubernetes":
		if ref["mode"] == "helm_release" {
			if recovery.ValidateHelmSnapshot(ref, base) != "" || recovery.ValidateHelmSnapshot(ref, v.snapshot) != "" {
				return 0, errWriteBlocked
			}
			uid = str(base["helm_revision_uid"])
			break
		}
		if base == nil || base["deployment_environment_type"] != "kubernetes" || base["mode"] != "kubernetes_workload" || base["kind"] != ref["kind"] || base["namespace"] != ref["namespace"] || base["name"] != ref["name"] {
			return 0, errWriteBlocked
		}
		workload, _ := base["workload"].(fields)
		meta, _ := workload["metadata"].(fields)
		uid = str(meta["uid"])
	default:
		return 0, errWriteBlocked
	}
	if uid == "" {
		return 0, errWriteBlocked
	}
	// The marker, attempt, run, exclusive claim and encrypted safety snapshot must all exist, or none may authorize the PATCH.
	r, e := tx.ExecContext(ctx, beginRecoveryAttemptSQL, now, v.executor.ResourceKey, c.ID, c.Owner, now, executor, executor, executor, executor)
	if e != nil {
		return 0, e
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return 0, errWriteBlocked
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO task_attempts(task_id,attempt,owner,started_at,state) VALUES(?,1,?,?,'running')`, c.ID, c.Owner, now); e != nil {
		return 0, e
	}
	r, e = tx.ExecContext(ctx, `INSERT INTO executor_run_history(executor_id,started_at,status,diagnostics,to_version,created_at) SELECT ?,?,'running',json_object('run_trigger','manual_rollback','snapshot_id',?,'actor',json_extract(payload,'$.actor')),?,? FROM tasks WHERE id=?`, executor, date, id, v.image, date, c.ID)
	if e != nil {
		return 0, e
	}
	run, e := r.LastInsertId()
	if e != nil {
		return 0, e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO executor_snapshot_claims(snapshot_id,executor_id,executor_run_id,claimed_at) VALUES(?,?,?,?)`, id, executor, run, date); e != nil {
		return 0, e
	}
	var safety int64
	if v.material.Kind == "ssh" {
		safety, e = q.insertSSHHistorySnapshot(ctx, tx, executor, run, "pre_rollback", date, base)
	} else {
		safety, e = q.insertEncryptedSnapshot(ctx, tx, executor, run, "pre_rollback", date, snapshotImage(base), base)
	}
	if e != nil {
		return 0, e
	}
	r, e = tx.ExecContext(ctx, `UPDATE tasks SET result=json_object('phase','recovering','mutation_started',json('true'),'run_id',?,'snapshot_id',?,'pre_rollback_snapshot_id',?,'target_uid',?) WHERE `+owned, run, id, safety, uid, c.ID, c.Owner, epoch(q.now()))
	if e == nil {
		if n, err := r.RowsAffected(); err != nil || n != 1 {
			return 0, errLeaseLost
		}
	}
	if e == nil && v.material.Kind == "portainer" && base["stack_type"] == "standalone_replica" {
		e = q.savePortainerRecoveryPoint(ctx, tx, c.ID, base)
	}
	return run, e
}
func (q *Queue) finishKubeRecovery(ctx context.Context, c Claim, run int64, verified bool, admitted recoveryInputs, snapshotID int64, newID string, op recovery.Prepared) error {
	var changed bool
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		at := q.now()
		now := epoch(at)
		date := at.Local().Format("2006-01-02T15:04:05.999999")
		if verified {
			// A live observation cannot settle a recovery against a binding edited during verification.
			executor := admitted.executor.Executor["id"].(int64)
			current, e := q.loadRecoveryInputs(ctx, tx, executor, snapshotID)
			if e == nil && newID != "" && admitted.material.Kind == "podman" {
				var matches bool
				if err := tx.QueryRowContext(ctx, `SELECT coalesce(json_extract(result,'$.replica_candidate_id')=?,0) FROM tasks WHERE id=?`, newID, c.ID).Scan(&matches); err != nil {
					return err
				}
				if !matches {
					e = recovery.ErrReview
				}
			}
			if e != nil || !reflect.DeepEqual(current, admitted) {
				verified = false
				changed = true
			} else if admitted.snapshot["mode"] == "helm_release" {
				result, ok := op.(interface{ RestoredHelmRevision() (int, string) })
				if !ok {
					return errWriteBlocked
				}
				revision, app := result.RestoredHelmRevision()
				// The new native revision is not a receipt for the previously submitted archive.
				if _, e = tx.ExecContext(ctx, `UPDATE executors SET target_ref=json_set(json_remove(target_ref,'$.chart_digest'),'$.chart_version',?,'$.chart_revision',?,'$.app_version',?),updated_at=? WHERE id=?`, str(admitted.snapshot["chart_version"]), revision, app, date, executor); e != nil {
					return e
				}
			} else if newID != "" {
				if _, e = tx.ExecContext(ctx, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_id',?),updated_at=? WHERE id=?`, newID, date, executor); e != nil {
					return e
				}
			}
			if verified && admitted.composePoint != nil {
				var replicas []string
				if group, ok := op.(interface{ RestoredReplicaIDs() []string }); ok {
					replicas = group.RestoredReplicaIDs()
				}
				if e = q.finishEngineComposeRestore(ctx, tx, c.ID, executor, run, admitted, replicas, now); errors.Is(e, errPayloadChanged) {
					verified = false
					changed = true
				} else if e != nil {
					return e
				}
			} else if verified && admitted.material.Kind == "podman" {
				historical, _ := admitted.snapshot["podman_target_lineage"].(fields)
				members, _ := historical["members"].([]any)
				if len(members) != 1 {
					return errWriteBlocked
				}
				m, _ := members[0].(fields)
				markerState := str(m["marker_state"])
				if markerState == "" {
					markerState = "managed"
				}
				if markerState != "managed" && markerState != "approved_unmanaged" {
					return errWriteBlocked
				}
				if e = advancePodmanMember(ctx, tx, executor, run, admitted.podmanGeneration, newID, markerState, now); e != nil {
					return e
				}
			}
		}
		state, status, outcome, msg := "needs_attention", "failed", "failed", "Recovery submission or rollout unconfirmed"
		var code any = "recovery_failed"
		if verified {
			state, status, outcome, msg = "succeeded", "success", "succeeded", "Snapshot restored and rollout verified"
			code = nil
		}
		var raw string
		var executor, snap int64
		e := tx.QueryRowContext(ctx, `UPDATE tasks SET state=?,error_code=?,message=?,owner=NULL,lease_until=NULL,updated_at=?,result=json_set(result,'$.phase','completed','$.recovery_outcome',?) WHERE `+owned+` AND kind='recover' AND json_extract(result,'$.run_id')=? AND json_type(result,'$.mutation_started')='true' RETURNING result,json_extract(payload,'$.executor_id'),json_extract(payload,'$.snapshot_id')`, state, code, msg, now, outcome, c.ID, c.Owner, now, run).Scan(&raw, &executor, &snap)
		if errors.Is(e, sql.ErrNoRows) {
			return errLeaseLost
		}
		if e != nil {
			return e
		}
		one := func(sql string, args ...any) error {
			r, e := tx.ExecContext(ctx, sql, args...)
			if e != nil {
				return e
			}
			n, e := r.RowsAffected()
			if e == nil && n != 1 {
				return errRunActive
			}
			return e
		}
		if e = one(`UPDATE executor_run_history SET status=?,message=?,finished_at=?,diagnostics=json_set(diagnostics,'$.recovery_outcome',?) WHERE id=? AND executor_id=? AND status='running' AND finished_at IS NULL`, status, msg, date, outcome, run, executor); e != nil {
			return e
		}
		if e = one(`UPDATE task_attempts SET state=?,error_code=?,message=?,result=?,finished_at=? WHERE task_id=? AND owner=? AND finished_at IS NULL`, state, code, msg, raw, now, c.ID, c.Owner); e != nil {
			return e
		}
		if verified && admitted.material.Kind == "ssh" {
			if e = q.unlockSSHHistorySafety(ctx, tx, c.ID, executor, run, date); e != nil {
				return e
			}
		}
		if e = one(`DELETE FROM executor_snapshot_claims WHERE executor_id=? AND executor_run_id=? AND snapshot_id=?`, executor, run, snap); e != nil {
			return e
		}
		if verified {
			// A successful restore of B cannot settle an older uncertain write to A after the executor was rebound.
			_, e = tx.ExecContext(ctx, `UPDATE tasks AS old SET state='failed',error_code='operator_reconciled' WHERE old.state='needs_attention' AND old.kind IN ('deploy','recover') AND old.id<? AND json_extract(old.payload,'$.executor_id')=? AND EXISTS(SELECT 1 FROM tasks restored WHERE restored.id=? AND json_extract(restored.payload,'$.config_identity')=json_extract(old.payload,'$.config_identity') AND (json_extract(old.result,'$.target_uid')=json_extract(restored.result,'$.target_uid') OR EXISTS(SELECT 1 FROM json_each(old.payload,'$.readiness_baseline.workloads') w WHERE json_extract(w.value,'$.metadata.uid')=json_extract(restored.result,'$.target_uid'))))`, c.ID, executor, c.ID)
		}
		return e
	})
	if err == nil && changed {
		return recovery.ErrReview
	}
	return err
}
