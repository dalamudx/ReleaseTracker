package sqlite

import (
	"context"
	"database/sql"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"reflect"
)

// ReviewKubeDeploymentTask reads evidence outside the transaction and rechecks the persisted task, binding and credential before returning it. It grants no write permission.
func (q *Queue) ReviewKubeDeploymentTask(ctx context.Context, executor, task int64, read deployplan.ServiceAdmissionRead) (deployplan.Evidence, error) {
	return q.reviewServiceDeploymentTask(ctx, executor, task, "kubernetes", "kubernetes_workload", read)
}
func (q *Queue) ReviewStackDeploymentTask(ctx context.Context, executor, task int64, read deployplan.ServiceAdmissionRead) (deployplan.Evidence, error) {
	return q.reviewServiceDeploymentTask(ctx, executor, task, "portainer", "portainer_stack", read)
}

// ReviewContainerDeploymentTask reads an explicitly bound single-container task; it does not authorize a write.
func (q *Queue) ReviewContainerDeploymentTask(ctx context.Context, executor, task int64, kind string, read deployplan.ServiceAdmissionRead) (deployplan.Evidence, error) {
	if kind != "docker" && kind != "podman" {
		return deployplan.Evidence{}, errSnapshotUnsupported
	}
	return q.reviewServiceDeploymentTask(ctx, executor, task, kind, "container", read)
}

func (q *Queue) ReviewComposeTask(ctx context.Context, executor, task int64, kind string, read deployplan.ServiceAdmissionRead) (deployplan.Evidence, error) {
	if kind != "docker" && kind != "podman" {
		return deployplan.Evidence{}, errSnapshotUnsupported
	}
	return q.reviewServiceDeploymentTask(ctx, executor, task, kind, "docker_compose", read)
}

type serviceTaskInputs struct {
	Executor deploymentSnapshot
	Material deployenv.Material
	Bindings deployplan.BoundServices
}

func (q *Queue) serviceTaskInputs(ctx context.Context, tx *sql.Tx, executor, task int64, kind, mode string) (serviceTaskInputs, error) {
	return q.loadServiceTaskInputs(ctx, tx, executor, task, kind, mode, false)
}

func (q *Queue) loadServiceTaskInputs(ctx context.Context, tx *sql.Tx, executor, task int64, kind, mode string, inspection bool) (v serviceTaskInputs, err error) {
	v.Executor, err = storedExecutorSnapshot(ctx, tx, executor, true)
	if err != nil {
		return
	}
	if v.Executor.Executor["deployment_environment_type"] != kind || objMode(v.Executor.Executor["target_ref"]) != mode {
		return v, errSnapshotUnsupported
	}
	v.Bindings, err = serviceBindingsFromSnapshot(ctx, tx, executor, task, kind, inspection, v.Executor)
	if err != nil {
		return
	}
	v.Material, err = q.runtimeMaterial(ctx, tx.QueryRowContext, v.Executor.Executor["deployment_environment_id"].(int64))
	return
}
func (q *Queue) reviewServiceDeploymentTask(ctx context.Context, executor, task int64, kind, mode string, read deployplan.ServiceAdmissionRead) (deployplan.Evidence, error) {
	if read == nil {
		return deployplan.Evidence{}, deployplan.ErrEvidence
	}
	load := func() (v serviceTaskInputs, e error) {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			var err error
			v, err = q.loadServiceTaskInputs(ctx, tx, executor, task, kind, mode, true)
			return err
		})
		return
	}
	before, e := load()
	if e != nil {
		return deployplan.Evidence{}, e
	}
	v, e := read(ctx, before.Material, before.Executor.Executor["target_ref"].(fields), q.JWTKey(), before.Bindings)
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
