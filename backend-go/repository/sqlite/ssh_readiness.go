package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
	"reflect"
)

// SSHDeploymentReadiness retains the run's own snapshot exemption, never another recovery's lock.
func (q *Queue) SSHDeploymentReadiness(read runtimeconn.SSHNativeRead) readiness.Probe {
	return func(ctx context.Context, executor, verification fields) (fields, error) {
		if read == nil {
			return nil, errSSHOwner
		}
		num, _ := executor["id"].(json.Number)
		id, e := num.Int64()
		if e != nil || id < 1 {
			return nil, errSSHOwner
		}
		snapshot := int64(0)
		diag, _ := verification["diagnostics"].(fields)
		if v := diag["snapshot_id"]; v != nil {
			n, ok := v.(json.Number)
			if !ok {
				return nil, errSSHOwner
			}
			snapshot, e = n.Int64()
			if e != nil || snapshot < 1 {
				return nil, errSSHOwner
			}
		}
		load := func() (host sshOwnerInputs, e error) {
			e = q.transaction(ctx, func(tx *sql.Tx) error {
				var err error
				host, err = q.sshOwnerForSnapshot(ctx, tx, id, snapshot)
				if err != nil {
					return err
				}
				if snapshot != 0 {
					var one int
					if err = tx.QueryRowContext(ctx, `SELECT 1 FROM executor_snapshots WHERE id=? AND executor_id=?`, snapshot, id).Scan(&one); err != nil {
						return errSSHOwner
					}
				}
				bindings := []any{}
				for _, b := range host.bindings {
					bindings = append(bindings, fields{"service": b.service, "tracker_source_id": b.source, "channel_name": b.channel})
				}
				if !sameBindingJSON(host.ref, executor["target_ref"]) || !sameBindingJSON(host.target.ID, executor["runtime_connection_id"]) || !sameBindingJSON(bindings, executor["service_bindings"]) {
					return errSSHOwner
				}
				return nil
			})
			return
		}
		before, e := load()
		if e != nil {
			return nil, e
		}
		names := []string{}
		for _, b := range before.bindings {
			names = append(names, b.service)
		}
		current, e := read(ctx, before.target, before.jump, before.ref, before.owner, names)
		if e != nil {
			return nil, e
		}
		after, e := load()
		if e != nil {
			return nil, e
		}
		if !reflect.DeepEqual(before, after) {
			return nil, errSSHOwner
		}
		return readiness.SSHNativeResult(current, verification), nil
	}
}
