package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"reflect"
)

var errSSHOwner = errors.New("ssh_compose_project_ownership_unverified")

type sshBinding struct {
	service, channel string
	source           int64
}
type sshOwnerInputs struct {
	owner    deployenv.SSHProjectOwner
	ref      fields
	bindings []sshBinding
	target   deployenv.Material
	jump     *deployenv.Material
}

func (q *Queue) sshOwnerInputs(ctx context.Context, tx *sql.Tx, id int64) (v sshOwnerInputs, e error) {
	return q.sshOwnerForSnapshot(ctx, tx, id, 0)
}
func (q *Queue) sshOwnerForSnapshot(ctx context.Context, tx *sql.Tx, id, snapshot int64) (v sshOwnerInputs, e error) {
	var connection int64
	var raw string
	e = tx.QueryRowContext(ctx, `SELECT e.deployment_environment_id,e.target_ref,o.runtime_key,o.project,o.working_dir FROM executors e JOIN ssh_compose_ownership o ON o.executor_id=e.id WHERE e.id=? AND e.enabled=1 AND e.deployment_environment_type='ssh' AND json_extract(e.target_ref,'$.mode')='ssh_compose' AND json_extract(e.target_ref,'$.project')=o.project AND o.runtime_key IS NOT NULL AND NOT EXISTS(SELECT 1 FROM executor_snapshots s WHERE s.executor_id=e.id AND s.locked=1 AND s.id<>?)`, id, snapshot).Scan(&connection, &raw, &v.owner.RuntimeKey, &v.owner.Project, &v.owner.Directory)
	if errors.Is(e, sql.ErrNoRows) {
		return v, errSSHOwner
	}
	if e != nil {
		return
	}
	if !configDigest.MatchString(v.owner.RuntimeKey) || v.owner.Directory == "" {
		return v, errSSHOwner
	}
	v.ref, e = materialJSON(&raw)
	if e != nil {
		return
	}
	rows, e := tx.QueryContext(ctx, `SELECT service,channel_name,tracker_source_id FROM executor_service_bindings WHERE executor_id=? ORDER BY service`, id)
	if e != nil {
		return v, e
	}
	defer rows.Close()
	for rows.Next() {
		var b sshBinding
		if e = rows.Scan(&b.service, &b.channel, &b.source); e != nil {
			return
		}
		v.bindings = append(v.bindings, b)
	}
	if e = rows.Err(); e != nil {
		return
	}
	if len(v.bindings) == 0 {
		return v, errSSHOwner
	}
	v.target, v.jump, e = q.sshMaterial(ctx, tx, connection)
	return
}

// CheckSSHProjectOwner is a read-only update preflight. Never create or transfer ownership here. A recovery claim or a mutation checkpoint needs its own admission.
func (q *Queue) CheckSSHProjectOwner(ctx context.Context, id int64, read deployenv.SSHProjectRead) error {
	if read == nil {
		return errSSHOwner
	}
	var before sshOwnerInputs
	if e := q.transaction(ctx, func(tx *sql.Tx) error { var e error; before, e = q.sshOwnerInputs(ctx, tx, id); return e }); e != nil {
		return e
	}
	actual, e := read(ctx, before.target, before.jump, before.ref)
	if e != nil {
		return e
	}
	if actual != before.owner {
		return errSSHOwner
	}
	return q.transaction(ctx, func(tx *sql.Tx) error {
		after, e := q.sshOwnerInputs(ctx, tx, id)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(before, after) {
			return errSSHOwner
		}
		return nil
	})
}
