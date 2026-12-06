package sqlite

import (
	"context"
	"database/sql"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"reflect"
)

// ReviewKubeDeploymentTask reads evidence outside the transaction and rechecks the persisted task, binding and credential before returning it. It grants no write permission.
func (q *Queue) ReviewKubeDeploymentTask(ctx context.Context, executor, task int64, read deployplan.KubeAdmissionRead) (deployplan.Evidence, error) {
	if read == nil {
		return deployplan.Evidence{}, deployplan.ErrEvidence
	}
	type inputs struct {
		Executor deploymentSnapshot
		Material runtimeconn.Material
		Bindings deployplan.BoundServices
	}
	load := func() (v inputs, e error) {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			var err error
			v.Executor, err = storedExecutorSnapshot(ctx, tx, executor, true)
			if err != nil {
				return err
			}
			if v.Executor.Executor["runtime_type"] != "kubernetes" || objMode(v.Executor.Executor["target_ref"]) != "kubernetes_workload" {
				return errSnapshotUnsupported
			}
			v.Bindings, err = q.queueServiceBindings(ctx, tx, executor, task, "kubernetes")
			if err != nil {
				return err
			}
			v.Material, err = q.runtimeMaterial(ctx, tx.QueryRowContext, v.Executor.Executor["runtime_connection_id"].(int64))
			return err
		})
		return
	}
	before, e := load()
	if e != nil {
		return deployplan.Evidence{}, e
	}
	v, e := read(ctx, before.Material, before.Executor.Executor["target_ref"].(fields), []byte(q.jwtSecret), before.Bindings)
	if e != nil {
		return deployplan.Evidence{}, e
	}
	after, e := load()
	if e != nil {
		return deployplan.Evidence{}, e
	}
	if !reflect.DeepEqual(before, after) {
		return deployplan.Evidence{}, errPayloadChanged
	}
	return v, nil
}
