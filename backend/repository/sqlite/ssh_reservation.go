package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
)

var errSSHReservation = fmt.Errorf("%w: SSH Compose project ownership conflict or unverified runtime", executormgmt.ErrConflict)

// Resolve legacy reservations on their own routes, never by project name alone.
func (q *Queue) reservationInputs(ctx context.Context, tx *sql.Tx, id, connection int64, ref fields) ([]sshOwnerInputs, error) {
	inputs := []sshOwnerInputs{{ref: ref}}
	connections := []int64{connection}
	rows, err := tx.QueryContext(ctx, `SELECT e.deployment_environment_id,e.target_ref FROM executors e
		LEFT JOIN ssh_compose_ownership o ON o.executor_id=e.id
		WHERE e.deployment_environment_type='ssh' AND e.id<>? AND json_extract(e.target_ref,'$.project')=?
		AND coalesce(o.runtime_key,'')='' ORDER BY e.id LIMIT 33`, id, ref["project"])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var conn int64
		if err := rows.Scan(&conn, &raw); err != nil {
			return nil, err
		}
		other, err := materialJSON(&raw)
		if err != nil || len(inputs) > 32 {
			return nil, errSSHReservation
		}
		inputs = append(inputs, sshOwnerInputs{ref: other})
		connections = append(connections, conn)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, conn := range connections {
		inputs[i].target, inputs[i].jump, err = q.sshMaterial(ctx, tx, conn)
		if err != nil {
			return nil, errSSHReservation
		}
	}
	return inputs, nil
}

type sshReservation struct {
	inputs []sshOwnerInputs
	owner  deployenv.SSHProjectOwner
}

// Keep remote reads outside the configuration transaction; recheck all routes before committing.
func (q *Queue) prepareSSHReservation(ctx context.Context, id int64, in executormgmt.ExecutorInput) (r sshReservation, err error) {
	if !strings.EqualFold(strings.TrimSpace(in.DeploymentEnvironmentType), "ssh") {
		return r, nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		v, err := validateExecutorTx(ctx, tx, in, &id)
		if err != nil {
			return err
		}
		if v.TargetRefMap["mode"] != "ssh_compose" || len(v.ServiceBindings) == 0 {
			return executormgmt.ErrInvalidInput
		}
		r.inputs, err = q.reservationInputs(ctx, tx, id, v.DeploymentEnvironmentID, v.TargetRefMap)
		return err
	})
	if err != nil {
		return r, err
	}
	for i, input := range r.inputs {
		owner, err := sshruntime.ReadProjectOwner(ctx, input.target, input.jump, input.ref)
		if err != nil || !configDigest.MatchString(owner.RuntimeKey) || owner.Project != input.ref["project"] || owner.RuntimeKey == r.owner.RuntimeKey {
			return r, errSSHReservation
		}
		if i == 0 {
			r.owner = owner
		}
	}
	return r, nil
}

func (q *Queue) reserveSSHProject(ctx context.Context, tx *sql.Tx, id int64, v validatedExecutor, r sshReservation) error {
	var kind, raw string
	var connection int64
	if err := tx.QueryRowContext(ctx, `SELECT deployment_environment_type,deployment_environment_id,target_ref FROM executors WHERE id=?`, id).Scan(&kind, &connection, &raw); err != nil {
		return err
	}
	if kind != "ssh" && v.DeploymentEnvironmentType != "ssh" {
		return nil
	}
	old, err := materialJSON(&raw)
	if err != nil || kind != v.DeploymentEnvironmentType || connection != v.DeploymentEnvironmentID {
		return errSSHReservation
	}
	for _, field := range []string{"mode", "project", "working_dir", "config_files", "env_files", "profiles", "tool", "discovery_id"} {
		if !sameBindingJSON(old[field], v.TargetRefMap[field]) {
			return errSSHReservation
		}
	}
	current, err := q.reservationInputs(ctx, tx, id, connection, v.TargetRefMap)
	if err != nil || !reflect.DeepEqual(current, r.inputs) {
		return errSSHReservation
	}
	var blocked bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM executor_run_history WHERE executor_id=?1 AND status IN ('queued','running'))
		OR EXISTS(SELECT 1 FROM executor_snapshots WHERE executor_id=?1 AND locked=1)
		OR EXISTS(SELECT 1 FROM executor_snapshot_claims WHERE executor_id=?1)
		OR EXISTS(SELECT 1 FROM ssh_compose_ownership WHERE executor_id<>?1 AND runtime_key=?2 AND project=?3)`, id, r.owner.RuntimeKey, r.owner.Project).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return errSSHReservation
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO ssh_compose_ownership(executor_id,runtime_key,project,working_dir) VALUES(?,?,?,?)
		ON CONFLICT(executor_id) DO UPDATE SET runtime_key=excluded.runtime_key,working_dir=excluded.working_dir
		WHERE project=excluded.project AND (coalesce(runtime_key,'')='' OR (runtime_key=excluded.runtime_key AND working_dir=excluded.working_dir))`, id, r.owner.RuntimeKey, r.owner.Project, r.owner.Directory)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errSSHReservation
	}
	return nil
}
