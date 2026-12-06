package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type stackWritePoint struct {
	before   serviceTaskInputs
	snapshot fields
	owner    map[string]string
}

// SubmitStackDeployment returns a receipt even when the remote outcome is uncertain; that boundary must never be replayed.
func (q *Queue) SubmitStackDeployment(ctx context.Context, c Claim, run int64, apply deployplan.StackApply) (receipt DeploymentWrite, err error) {
	if apply == nil || c.Kind != "deploy" || run <= 0 {
		return receipt, errWriteBlocked
	}
	var before serviceTaskInputs
	var owner map[string]string
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		var executor int64
		if e := tx.QueryRowContext(ctx, `SELECT json_extract(payload,'$.executor_id') FROM tasks WHERE `+owned+` AND kind='deploy' AND json_type(result,'$.mutation_started')='false' AND json_extract(result,'$.run_id')=?`, c.ID, c.Owner, epoch(q.now()), run).Scan(&executor); e != nil {
			return errWriteBlocked
		}
		var e error
		before, e = q.serviceTaskInputs(ctx, tx, executor, c.ID, "portainer", "portainer_stack")
		if e == nil {
			owner, e = stackOwner(ctx, tx, c.ID)
		}
		return e
	})
	if err != nil {
		return
	}
	called := false
	err = apply(ctx, before.Material, before.Executor.Executor["target_ref"].(fields), []byte(q.jwtSecret), before.Bindings, owner, func(ctx context.Context, ev deployplan.Evidence, snapshot, baseline fields) error {
		if called || baseline["kind"] != "portainer_stack" {
			return errWriteBlocked
		}
		called = true
		b, e := json.Marshal(baseline)
		if e != nil {
			return e
		}
		receipt, e = q.checkpointRuntimeWrite(ctx, c, run, ev, b, nil, nil, &stackWritePoint{before, snapshot, owner})
		return e
	})
	if err == nil && receipt.task == 0 {
		err = errWriteBlocked
	}
	return
}
func stackOwner(ctx context.Context, tx *sql.Tx, task int64) (map[string]string, error) {
	var installation, target string
	err := tx.QueryRowContext(ctx, `SELECT i.installation_id,p.target_id FROM deployment_plans p JOIN managed_deployment_identity i ON i.singleton=1 WHERE p.task_id=? ORDER BY p.id DESC LIMIT 1`, task).Scan(&installation, &target)
	if err != nil {
		return nil, err
	}
	if installation == "" || target == "" {
		return nil, errManagedMissing
	}
	return map[string]string{"releasetracker.io/managed-by": installation, "releasetracker.io/target-id": target, "releasetracker.io/schema": "1", "releasetracker.io/deployment-id": strconv.FormatInt(task, 10)}, nil
}
func (q *Queue) saveStackWritePoint(ctx context.Context, tx *sql.Tx, id, run int64, c Claim, ev deployplan.Evidence, p *stackWritePoint) error {
	now, e := q.serviceTaskInputs(ctx, tx, id, c.ID, "portainer", "portainer_stack")
	if e != nil {
		return e
	}
	owner, e := stackOwner(ctx, tx, c.ID)
	if e != nil {
		return e
	}
	if !reflect.DeepEqual(p.before, now) || !reflect.DeepEqual(p.owner, owner) {
		return errPayloadChanged
	}
	s := p.snapshot
	ref := now.Executor.Executor["target_ref"].(fields)
	if ev.Recovery != "stack_config" || s["runtime_type"] != "portainer" || s["stack_type"] != "standalone" || s["project_name"] != ref["stack_name"] || s["stack_name"] != ref["stack_name"] || !sameBindingJSON(s["stack_id"], ref["stack_id"]) || !sameBindingJSON(s["endpoint_id"], ref["endpoint_id"]) || str(s["stack_file"]) == "" {
		return errWriteBlocked
	}
	inv, _ := s["recovery_evidence"].(fields)
	members, _ := inv["services"].(fields)
	if len(members) != len(now.Bindings) || str(inv["engine_id"]) == "" {
		return errWriteBlocked
	}
	images, _ := ev.Configuration["current_services"].(fields)
	current := map[string]string{}
	digests := map[string]string{}
	for name := range now.Bindings {
		current[name] = str(images[name])
		digests[name] = now.Bindings[name].Digest
		m, _ := members[name].(fields)
		hexID, ok := strings.CutPrefix(str(m["image_id"]), "sha256:")
		if m["image"] != images[name] || !ok || !configDigest.MatchString(hexID) {
			return errWriteBlocked
		}
	}
	targets, e := now.Bindings.Resolve(current)
	if e != nil {
		return e
	}
	services := []fields{}
	for _, name := range slices.Sorted(maps.Keys(targets)) {
		status := "updated"
		if targets[name] == current[name] {
			status = "skipped"
		}
		services = append(services, fields{"service": name, "status": status, "from_version": current[name], "to_version": targets[name]})
	}
	point, e := json.Marshal(fields{"engine_id": inv["engine_id"], "owner": owner, "targets": targets, "digests": digests, "services": services})
	if e != nil {
		return e
	}
	sid, e := q.insertEncryptedSnapshot(ctx, tx, id, run, "pre_update", q.now().Local().Format("2006-01-02T15:04:05.999999"), s["image_at_capture"], s)
	if e != nil {
		return e
	}
	r, e := tx.ExecContext(ctx, `UPDATE tasks SET payload=json_set(payload,'$.stack_submission',json(?)),result=json_set(result,'$.snapshot_id',?) WHERE `+owned, string(point), sid, c.ID, c.Owner, epoch(q.now()))
	if e != nil {
		return e
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return errLeaseLost
	}
	return nil
}
