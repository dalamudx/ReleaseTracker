package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"strconv"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
)

func (q *Queue) capturePortainerSnapshot(ctx context.Context, executor int64, m deployenv.Material, ref fields) (fields, error) {
	var identity string
	var bound []string
	var point fields
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		s, err := storedExecutorSnapshot(ctx, tx, executor, true)
		if err != nil {
			return err
		}
		if s.Executor["deployment_environment_type"] != "portainer" || s.Connection["enabled"] != true || !sameBindingJSON(ref, s.Executor["target_ref"]) {
			return recovery.ErrReview
		}
		current, err := q.runtimeMaterial(ctx, tx.QueryRowContext, s.Executor["deployment_environment_id"].(int64))
		if err != nil || !reflect.DeepEqual(m, current) {
			return recovery.ErrReview
		}
		identity = s.Identity
		bindings, _ := s.Executor["service_bindings"].([]any)
		for _, item := range bindings {
			row, _ := item.(fields)
			bound = append(bound, str(row["service"]))
		}
		if len(bound) == 1 {
			var raw string
			err = tx.QueryRowContext(ctx, `SELECT `+stackReplicaReceiptSQL+` FROM tasks t WHERE t.id=(`+latestMutation+`)
				AND json_extract(t.payload,'$.config_identity')=? AND (json_type(t.payload,'$.stack_submission.replica_intent')='object'
				OR json_type(t.result,'$.stack_restore')='object')`, executor, identity).Scan(&raw)
			if err == sql.ErrNoRows {
				return nil
			}
			if err == nil {
				point, err = materialJSON(&raw)
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	client, err := runtimeprobe.NewPortainer(m)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	snap, err := client.CaptureBoundStackSnapshot(ctx, ref, bound, point)
	if err != nil {
		return nil, err
	}
	snap["config_identity"] = identity
	return snap, nil
}

// Only the public identity and image coordinates are carried past snapshot retention.
func (q *Queue) savePortainerRecoveryPoint(ctx context.Context, tx *sql.Tx, task int64, base fields) error {
	if base["stack_type"] != "standalone_replica" {
		return nil
	}
	point, _ := base["replica_successor"].(fields)
	if point == nil || !imageSHA256.MatchString(str(point["image_id"])) {
		return errWriteBlocked
	}
	raw, err := json.Marshal(point)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.stack_restore',json(?))
		WHERE id=? AND kind='recover' AND state='running' AND json_extract(result,'$.mutation_started')=1
		AND json_type(result,'$.stack_restore') IS NULL`, string(raw), task)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errWriteBlocked
	}
	return nil
}

// A recovery intent is not a receipt until the original task verified all candidates.
const stackReplicaReceiptSQL = `CASE WHEN t.kind='deploy' THEN json_extract(t.payload,'$.stack_submission')
	WHEN t.state='succeeded' AND json_extract(t.result,'$.recovery_outcome')='succeeded' THEN
	json_set(coalesce(json_extract(t.result,'$.stack_restore'),'{}'),
		'$.candidate_id',json_extract(t.result,'$.replica_candidate_id'),
		'$.candidate_ids',json_extract(t.result,'$.replica_candidate_ids')) END`

func (q *Queue) bindPortainerRecovery(ctx context.Context, tx *sql.Tx, executor, id int64, v *recoveryInputs) error {
	delete(v.snapshot, "replica_receipt")
	bindings, _ := v.executor.Executor["service_bindings"].([]any)
	if len(bindings) != 1 {
		return recovery.ErrReview
	}
	binding, _ := bindings[0].(fields)
	service := str(binding["service"])
	var trigger string
	var run int64
	err := tx.QueryRowContext(ctx, `SELECT trigger,coalesce(executor_run_id,0) FROM executor_snapshots WHERE id=? AND executor_id=?`, id, executor).Scan(&trigger, &run)
	if err != nil {
		return err
	}
	var point fields
	if trigger == "manual" {
		if v.snapshot["config_identity"] != v.executor.Identity {
			return recovery.ErrReview
		}
		point, _ = v.snapshot["replica_origin"].(fields)
	}
	olds, group := v.snapshot["replica_restore_secret"].([]any)
	if !group {
		olds = []any{v.snapshot["replica_restore_secret"]}
	}
	ids := make([]string, len(olds))
	seen := map[string]bool{}
	var image string
	for i, item := range olds {
		old, _ := item.(fields)
		ids[i] = str(old["Id"])
		if !configDigest.MatchString(ids[i]) || seen[ids[i]] || i > 0 && old["Image"] != image {
			return recovery.ErrReview
		}
		seen[ids[i]], image = true, str(old["Image"])
	}
	if trigger == "manual" && !reflect.DeepEqual(ids, stackCandidateIDs(point)) {
		return recovery.ErrReview
	}
	// Follow each old -> new ID edge. A same-name replacement cannot bridge a gap.
	rows, err := tx.QueryContext(ctx, `SELECT t.kind,json_extract(t.payload,'$.config_identity'),json_extract(t.result,'$.run_id'),
		CASE t.kind WHEN 'deploy' THEN json_extract(t.result,'$.snapshot_id') ELSE json_extract(t.result,'$.pre_rollback_snapshot_id') END AS checkpoint,
		`+stackReplicaReceiptSQL+` FROM tasks t WHERE json_extract(t.payload,'$.executor_id')=? AND checkpoint>=?
		AND t.kind IN ('deploy','recover') AND json_extract(t.result,'$.mutation_started')=1
		AND NOT (t.kind='recover' AND t.state='running' AND EXISTS (SELECT 1 FROM executor_snapshot_claims c
			WHERE c.executor_id=? AND c.executor_run_id=json_extract(t.result,'$.run_id') AND c.snapshot_id=json_extract(t.payload,'$.snapshot_id')))
		ORDER BY (SELECT max(a.id) FROM task_attempts a WHERE a.task_id=t.id),t.id`, executor, id, executor)
	if err != nil {
		return err
	}
	defer rows.Close()
	evidence, _ := v.snapshot["recovery_evidence"].(fields)
	for rows.Next() {
		var kind, identity string
		var raw *string
		var origin, checkpoint int64
		if err := rows.Scan(&kind, &identity, &origin, &checkpoint, &raw); err != nil {
			return err
		}
		if point == nil && (checkpoint != id || origin != run || !(trigger == "pre_update" && kind == "deploy" || trigger == "pre_rollback" && kind == "recover")) {
			return recovery.ErrReview
		}
		point, err = materialJSON(raw)
		intent, _ := point["replica_intent"].(fields)
		owner, _ := point["owner"].(fields)
		if err != nil || identity != v.executor.Identity || intent["service"] != service || intent["engine_id"] != evidence["engine_id"] {
			return recovery.ErrReview
		}
		if kind == "deploy" && len(owner) != 4 || kind == "recover" && !imageSHA256.MatchString(str(point["image_id"])) {
			return recovery.ErrReview
		}
		slots := []any{intent}
		if members, ok := intent["members"].([]any); ok {
			slots = members
		}
		next := stackCandidateIDs(point)
		if len(slots) != len(ids) || len(next) != len(ids) {
			return recovery.ErrReview
		}
		for n, raw := range slots {
			slot, _ := raw.(fields)
			if slot["replica"] != strconv.Itoa(n+1) || slot["previous_container_id"] != ids[n] || image != "" && slot["previous_image_id"] != image || seen[next[n]] {
				return recovery.ErrReview
			}
			seen[next[n]] = true
		}
		ids, image = next, str(point["image_id"])
	}
	if err := rows.Err(); err != nil {
		return err
	}
	intent, _ := point["replica_intent"].(fields)
	if service == "" || intent["service"] != service || len(ids) == 0 {
		return recovery.ErrReview
	}
	v.snapshot["replica_receipt"] = point
	return nil
}
