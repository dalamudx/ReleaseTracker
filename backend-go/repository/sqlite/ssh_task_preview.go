package sqlite

import (
	"context"
	"database/sql"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"reflect"
)

func (q *Queue) ReviewSSHDeploymentTask(ctx context.Context, executor, task int64, read deployplan.SSHAdmissionRead) (deployplan.Evidence, error) {
	var result deployplan.Evidence
	if read == nil {
		return result, errSSHOwner
	}
	_, e := q.PreviewSSHSourceTask(ctx, executor, task, func(ctx context.Context, m runtimeconn.Material, j *runtimeconn.Material, ref fields, owner runtimeconn.SSHProjectOwner, key []byte, b deployplan.BoundServices) (runtimeconn.SSHSourceReview, error) {
		var err error
		result, err = read(ctx, m, j, ref, owner, key, b)
		return runtimeconn.SSHSourceReview{}, err
	})
	if e != nil {
		return deployplan.Evidence{}, e
	}
	return result, nil
}

type sshTaskInputs struct {
	host     sshOwnerInputs
	bindings deployplan.BoundServices
}

func (q *Queue) sshTaskInputs(ctx context.Context, tx *sql.Tx, executor, task int64) (v sshTaskInputs, e error) {
	v.host, e = q.sshOwnerInputs(ctx, tx, executor)
	if e != nil {
		return
	}
	v.bindings, e = q.sshQueueBindings(ctx, tx, executor, task)
	return
}

// PreviewSSHSourceTask is worker-internal, not a remote write permit. It accepts only IDs, not caller-supplied service names or images. Never hold a database transaction over SSH.
func (q *Queue) PreviewSSHSourceTask(ctx context.Context, executor, task int64, read deployplan.SSHSourceRead) (runtimeconn.SSHSourceReview, error) {
	var zero runtimeconn.SSHSourceReview
	if read == nil {
		return zero, errSSHOwner
	}
	load := func() (v sshTaskInputs, e error) {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			var err error
			v.host, err = q.sshOwnerInputs(ctx, tx, executor)
			if err != nil {
				return err
			}
			v.bindings, err = q.serviceBindings(ctx, tx, executor, task, "ssh", true)
			return err
		})
		return
	}
	before, e := load()
	if e != nil {
		return zero, e
	}
	v, e := read(ctx, before.host.target, before.host.jump, before.host.ref, before.host.owner, q.JWTKey(), before.bindings)
	if e != nil {
		return zero, e
	}
	after, e := load()
	if e != nil {
		return zero, e
	}
	if !reflect.DeepEqual(before, after) {
		return zero, errPayloadChanged
	}
	return v, nil
}
