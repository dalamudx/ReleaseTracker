package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"reflect"
)

type sshRecoveryInputs struct {
	host                    sshOwnerInputs
	executor, snapshot      int64
	payload                 fields
	action, identity, scope string
}

func (q *Queue) loadSSHRecovery(ctx context.Context, tx *sql.Tx, task int64) (v sshRecoveryInputs, e error) {
	var executor, snapshot int64
	var identity, scope string
	err := tx.QueryRowContext(ctx, `SELECT s.executor_id,s.id,json_extract(t.payload,'$.action'),json_extract(t.payload,'$.config_identity'),t.resource_key FROM tasks t JOIN executor_snapshots s ON s.id=json_extract(t.payload,'$.snapshot_id') AND s.executor_id=json_extract(t.payload,'$.executor_id') WHERE t.id=? AND t.kind='recover' AND EXISTS(SELECT 1 FROM task_triggers g WHERE g.task_id=t.id AND g.trigger_mode='manual') AND t.state IN ('queued','running') AND s.locked=1`, task).Scan(&executor, &snapshot, &v.action, &identity, &scope)
	if err != nil {
		return v, err
	}
	v.snapshot = snapshot
	v.executor = executor
	v.identity = identity
	v.scope = scope
	if v.action != "restore_files" && v.action != "verify_and_unlock" {
		return v, errSSHOwner
	}
	s, err := readExecutorSnapshot(ctx, tx, executor, true, true)
	if err != nil {
		return v, err
	}
	if s.Identity != identity || s.ResourceKey != scope {
		return v, errPayloadChanged
	}
	v.host, err = q.sshOwnerForSnapshot(ctx, tx, executor, snapshot)
	if err != nil {
		return v, err
	}
	v.payload, err = q.verifiedSnapshot(ctx, tx.QueryRowContext, executor, snapshot, true)
	if err != nil {
		return v, err
	}
	previous, _ := v.payload["previous_images"].(fields)
	if len(previous) == 0 {
		return v, errSSHOwner
	}
	bound := map[string]bool{}
	for _, b := range v.host.bindings {
		bound[b.service] = true
	}
	for name, image := range previous {
		if !bound[name] || str(image) == "" {
			return v, errSSHOwner
		}
	}
	id, _ := v.payload["connection_id"].(json.Number)
	n, err := id.Int64()
	if err != nil || n != v.host.target.ID {
		return v, errSSHOwner
	}
	m := fields{}
	for _, k := range []string{"host", "port", "username", "host_key", "proxy_connection_id"} {
		m[k] = v.host.target.Config[k]
	}
	if !sameBindingJSON(m, v.payload["connection_identity"]) {
		return v, errSSHOwner
	}
	return v, nil
}

// PreviewSSHRecoveryTask checks the requested locked snapshot, paired key and current connection both before and after SSH. Never mark a recovery complete here.
func (q *Queue) PreviewSSHRecoveryTask(ctx context.Context, task int64, read runtimeconn.SSHRecoveryRead) (runtimeconn.SSHRecoveryReview, error) {
	var zero runtimeconn.SSHRecoveryReview
	if read == nil {
		return zero, errSSHOwner
	}
	load := func() (v sshRecoveryInputs, e error) {
		e = q.transaction(ctx, func(tx *sql.Tx) error { var err error; v, err = q.loadSSHRecovery(ctx, tx, task); return err })
		return
	}
	before, e := load()
	if e != nil {
		return zero, e
	}
	v, e := read(ctx, before.host.target, before.host.jump, before.host.ref, before.host.owner, before.payload, before.action)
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
