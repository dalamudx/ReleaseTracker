package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
)

// StackDeploymentReadiness uses the submitted coordinates even after a newer source check.
func (q *Queue) StackDeploymentReadiness(read func(context.Context, runtimeconn.Material, fields, fields) (fields, fields, error)) readiness.Probe {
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
		load := func() (m runtimeconn.Material, err error) {
			err = q.transaction(ctx, func(tx *sql.Tx) error {
				var identity, saved string
				e := tx.QueryRowContext(ctx, `SELECT json_extract(t.payload,'$.config_identity'),json_extract(t.payload,'$.stack_submission') FROM deployment_observations o JOIN tasks t ON t.id=o.task_id WHERE o.executor_id=? AND o.run_id=? AND o.state='waiting' AND t.kind='deploy' AND t.state='running' AND t.owner IS NULL AND t.resource_key='readiness:'||t.id AND json_extract(t.result,'$.run_id')=o.run_id AND json_extract(t.result,'$.mutation_complete')=1`, executorID, verification["run_id"]).Scan(&identity, &saved)
				if e != nil {
					return e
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
				m, e = q.runtimeMaterial(ctx, tx.QueryRowContext, s.Executor["runtime_connection_id"].(int64))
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
