package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"maps"
	"reflect"
	"slices"
	"strings"
)

func validSSHPointLock(owner runtimeconn.SSHProjectOwner, p fields) bool {
	t := str(p["lock_token"])
	if len(t) != 32 || strings.ToLower(t) != t || str(p["lock_path"]) != owner.LockPath() {
		return false
	}
	_, e := hex.DecodeString(t)
	return e == nil
}

// Worker-private inputs captured before SSH I/O. A generic deployment checkpoint must never grant this authority.
type sshWritePoint struct {
	before  sshTaskInputs
	payload fields
}

func (q *Queue) verifySSHWritePoint(ctx context.Context, tx *sql.Tx, id int64, c Claim, ev deployplan.Evidence, point *sshWritePoint) (deploymentSnapshot, error) {
	var no deploymentSnapshot
	now, e := q.sshTaskInputs(ctx, tx, id, c.ID)
	if e != nil {
		return no, e
	}
	if !reflect.DeepEqual(now, point.before) || ev.Recovery != "ssh_files" {
		return no, errSSHOwner
	}
	m := point.payload
	markers, e := stackOwner(ctx, tx, c.ID)
	if e != nil || !sameBindingJSON(m["managed_markers"], markers) {
		return no, errWriteBlocked
	}
	if !sameBindingJSON(m["connection_identity"], now.host.target.SSHSnapshotIdentity()) || !validSSHPointLock(now.host.owner, m) {
		return no, errWriteBlocked
	}
	if !sameBindingJSON(m["target"], ev.Configuration["target"]) || !sameBindingJSON(m["previous_images"], ev.Configuration["current_services"]) || !sameBindingJSON(m["connection_id"], now.host.target.ID) || str(m["host_key"]) == "" || m["host_key"] != now.host.target.Config["host_key"] || !configDigest.MatchString(str(m["plan_id"])) {
		return no, errWriteBlocked
	}
	images, ok := ev.Configuration["current_services"].(fields)
	if !ok || len(images) != len(now.bindings) {
		return no, errWriteBlocked
	}
	for svc := range now.bindings {
		if str(images[svc]) == "" {
			return no, errWriteBlocked
		}
	}
	if !validSSHFiles(m, images, now.bindings) {
		return no, errWriteBlocked
	}
	return readExecutorSnapshot(ctx, tx, id, true, true)
}

// Reconstruct the file plan from the actual backup bytes and the current service bindings, not a caller-supplied list of target images.
func validSSHFiles(p, images fields, bindings deployplan.BoundServices) bool {
	model, ok := p["target"].(fields)
	if !ok {
		return false
	}
	inputs, ok := p["inputs"].(fields)
	if !ok || len(inputs) == 0 {
		return false
	}
	for _, v := range inputs {
		if v != nil && !configDigest.MatchString(str(v)) {
			return false
		}
	}
	changes, ok := p["changes"].([]any)
	if !ok || len(changes) > 1 {
		return false
	}
	files := []any{}
	for _, v := range changes {
		ch, _ := v.(fields)
		path := str(ch["path"])
		prior, exists := inputs[path]
		before, present := ch["before"]
		if !exists || !present || !configDigest.MatchString(str(ch["after_sha256"])) {
			return false
		}
		if before == nil {
			if prior != nil || model["write_strategy"] != "override" {
				return false
			}
		} else {
			b, ok := before.(string)
			if !ok {
				return false
			}
			h := sha256.Sum256([]byte(b))
			if str(prior) != hex.EncodeToString(h[:]) {
				return false
			}
		}
		files = append(files, fields{"path": path, "before_sha256": prior, "after_sha256": ch["after_sha256"]})
	}
	current := map[string]string{}
	for k, v := range images {
		current[k] = str(v)
	}
	desired, e := bindings.Resolve(current)
	if e != nil {
		return false
	}
	services := []any{}
	for _, s := range slices.Sorted(maps.Keys(desired)) {
		services = append(services, fields{"service": s, "current_image": current[s], "target_image": desired[s]})
	}
	id, e := deployplan.SSHFilePlanID(model, inputs, services, files)
	return e == nil && id == str(p["plan_id"])
}

// Insert the encrypted recovery point in the same transaction as mutation_started. No snapshot, no write receipt.
func (q *Queue) saveSSHWritePoint(ctx context.Context, tx *sql.Tx, c Claim, id, run int64, payload fields) error {
	wire, sum, e := q.encodeSSHRecoverySnapshot(payload)
	if e != nil {
		return e
	}
	date := q.now().Local().Format("2006-01-02T15:04:05.999999")
	r, e := tx.ExecContext(ctx, `INSERT INTO executor_snapshots(executor_id,executor_run_id,trigger,snapshot_data,locked,created_at,updated_at,snapshot_format_version,snapshot_size_bytes,snapshot_sha256) VALUES(?,?,'pre_update',?,1,?,?,1,?,?)`, id, run, string(wire), date, date, len(wire), sum)
	if e != nil {
		return e
	}
	sid, e := r.LastInsertId()
	if e != nil {
		return e
	}
	r, e = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.snapshot_id',?) WHERE `+owned, sid, c.ID, c.Owner, epoch(q.now()))
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e == nil && n != 1 {
		return errLeaseLost
	}
	return e
}
