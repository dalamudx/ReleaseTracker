package sqlite

import (
	"context"
	"database/sql"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"reflect"
)

// PreviewSSHSourceTask is worker-internal, not a remote write permit. It accepts only IDs, not caller-supplied service names or images. Never hold a database transaction over SSH.
func (q *Queue) PreviewSSHSourceTask(ctx context.Context, executor, task int64, read deployplan.SSHSourceRead) (runtimeconn.SSHSourceReview, error) {
	var zero runtimeconn.SSHSourceReview
	if read == nil {
		return zero, errSSHOwner
	}
	type inputs struct {
		host     sshOwnerInputs
		bindings deployplan.BoundServices
	}
	load := func() (v inputs, e error) {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			var err error
			v.host, err = q.sshOwnerInputs(ctx, tx, executor)
			if err != nil {
				return err
			}
			v.bindings, err = q.sshQueueBindings(ctx, tx, executor, task)
			return err
		})
		return
	}
	before, e := load()
	if e != nil {
		return zero, e
	}
	v, e := read(ctx, before.host.target, before.host.jump, before.host.ref, before.host.owner, []byte(q.jwtSecret), before.bindings)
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
