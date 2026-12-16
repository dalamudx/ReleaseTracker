package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

func stackCandidateIDs(point fields) []string {
	i, _ := point["replica_intent"].(fields)
	if i == nil {
		return nil
	}
	raw := []any{point["candidate_id"]}
	if members, ok := i["members"].([]any); ok {
		raw, _ = point["candidate_ids"].([]any)
		if len(raw) != len(members) || len(raw) < 2 {
			return nil
		}
	}
	ids := make([]string, len(raw))
	seen := map[string]bool{}
	for n, v := range raw {
		id := str(v)
		if !configDigest.MatchString(id) || seen[id] {
			return nil
		}
		seen[id] = true
		ids[n] = id
	}
	return ids
}

// StackReplicaDeploymentReadiness shares the full-stack observer's before/after binding and lease checks.
func (q *Queue) StackReplicaDeploymentReadiness(read func(context.Context, deployenv.Material, fields, fields, []byte, []string, map[string]string) ([]fields, error)) readiness.Probe {
	return q.StackDeploymentReadiness(func(ctx context.Context, m deployenv.Material, ref, point fields) (fields, fields, error) {
		i, _ := point["replica_intent"].(fields)
		ids := stackCandidateIDs(point)
		if read == nil || len(ids) == 0 {
			return nil, nil, errWriteBlocked
		}
		owner := map[string]string{}
		markers, _ := point["owner"].(fields)
		for k, v := range markers {
			owner[k] = str(v)
		}
		rows, e := read(ctx, m, ref, i, q.JWTKey(), ids, owner)
		if e != nil {
			return nil, nil, e
		}
		if len(rows) != len(ids) {
			return nil, nil, errWriteBlocked
		}
		list := make([]any, len(rows))
		iid := str(rows[0]["image_id"])
		for n, row := range rows {
			if row["id"] != ids[n] || row["image"] != i["approved_image"] || row["image_id"] != iid || !imageSHA256.MatchString(iid) {
				return nil, nil, errWriteBlocked
			}
			list[n] = row
		}
		name := str(i["service"])
		return fields{"kind": "portainer_stack", "containers": fields{name: list}}, fields{name: iid}, nil
	})
}

// StackDeploymentReadiness uses the submitted coordinates even after a newer source check.
func (q *Queue) StackDeploymentReadiness(read func(context.Context, deployenv.Material, fields, fields) (fields, fields, error)) readiness.Probe {
	return func(ctx context.Context, executor, verification fields) (fields, error) {
		id, ok := executor["id"].(json.Number)
		if !ok || read == nil || objMode(executor["target_ref"]) != "portainer_stack" {
			return nil, errWriteBlocked
		}
		executorID, e := id.Int64()
		if e != nil {
			return nil, e
		}
		point, _ := verification["readiness_context"].(fields)
		if len(point) == 0 {
			return fields{"outcome": "unsupported", "message": "Portainer submission evidence incomplete", "services": []any{}}, nil
		}
		load := func() (m deployenv.Material, err error) {
			err = q.transaction(ctx, func(tx *sql.Tx) error {
				var identity, saved string
				var watchTask sql.NullInt64
				e := tx.QueryRowContext(ctx, `SELECT json_extract(d.payload,'$.config_identity'),json_extract(d.payload,'$.stack_submission'),
					CASE WHEN EXISTS(SELECT 1`+observableReadiness+`
					AND o.state='waiting' AND o.executor_id=original.executor_id AND o.run_id=original.run_id
					AND (o.task_id=original.task_id OR (parent.task_id IS NOT NULL AND original.state IN ('completed','blocked') AND original.outcome!='healthy')))
					THEN 0 ELSE (SELECT o.task_id`+watchCandidates+` AND o.executor_id=original.executor_id AND o.run_id=original.run_id) END
					FROM deployment_observations original JOIN tasks d ON d.id=original.task_id
					WHERE original.executor_id=? AND original.run_id=? AND d.kind='deploy'
					AND json_extract(d.payload,'$.executor_id')=original.executor_id AND json_extract(d.result,'$.run_id')=original.run_id
					AND json_extract(d.result,'$.mutation_complete')=1`, executorID, verification["run_id"]).Scan(&identity, &saved, &watchTask)
				if e != nil {
					return e
				}
				if !watchTask.Valid {
					return errWriteBlocked
				}
				if watchTask.Int64 != 0 {
					if _, e := readWatchInput(ctx, tx, watchTask.Int64); e != nil {
						return e
					}
				}
				sub, e := materialJSON(&saved)
				if e != nil || !reflect.DeepEqual(point, sub) {
					return errPayloadChanged
				}
				s, e := storedExecutorSnapshot(ctx, tx, executorID, true)
				if e != nil {
					return e
				}
				if s.Identity != identity || !sameBindingJSON(executor["target_ref"], s.Executor["target_ref"]) {
					return errPayloadChanged
				}
				m, e = q.runtimeMaterial(ctx, tx.QueryRowContext, s.Executor["deployment_environment_id"].(int64))
				return e
			})
			return
		}
		before, e := load()
		if e != nil {
			return nil, e
		}
		current, immutable, e := read(ctx, before, executor["target_ref"].(fields), point)
		if e != nil {
			return nil, e
		}
		after, e := load()
		if e != nil || !reflect.DeepEqual(before, after) {
			return nil, errPayloadChanged
		}
		targets, _ := point["targets"].(fields)
		owner, _ := point["owner"].(fields)
		return readiness.StackNativeResult(current, verification, targets, immutable, owner), nil
	}
}
