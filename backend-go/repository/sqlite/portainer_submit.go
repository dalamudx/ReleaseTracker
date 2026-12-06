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
	replica  bool
}

// SubmitStackDeployment returns a receipt even when the remote outcome is uncertain; that boundary must never be replayed.
func (q *Queue) SubmitStackDeployment(ctx context.Context, c Claim, run int64, apply deployplan.StackApply) (receipt DeploymentWrite, err error) {
	return q.submitStack(ctx, c, run, apply, nil)
}

// SubmitStackReplica never falls back to a whole-stack write.
func (q *Queue) SubmitStackReplica(ctx context.Context, c Claim, run int64, apply deployplan.StackReplicaApply) (DeploymentWrite, error) {
	return q.submitStack(ctx, c, run, nil, apply)
}

func (q *Queue) submitStack(ctx context.Context, c Claim, run int64, apply deployplan.StackApply, replica deployplan.StackReplicaApply) (receipt DeploymentWrite, err error) {
	if (apply == nil) == (replica == nil) || c.Kind != "deploy" || run <= 0 {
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
	checkpoint := func(ctx context.Context, ev deployplan.Evidence, snapshot, baseline fields) error {
		if called || baseline["kind"] != "portainer_stack" {
			return errWriteBlocked
		}
		called = true
		b, e := json.Marshal(baseline)
		if e != nil {
			return e
		}
		receipt, e = q.checkpointRuntimeWrite(ctx, c, run, ev, b, nil, nil, &stackWritePoint{before, snapshot, owner, replica != nil})
		return e
	}
	ref := before.Executor.Executor["target_ref"].(fields)
	if replica == nil {
		err = apply(ctx, before.Material, ref, []byte(q.jwtSecret), before.Bindings, owner, checkpoint)
	} else {
		recorded := false
		err = replica(ctx, before.Material, ref, []byte(q.jwtSecret), before.Bindings, owner, checkpoint, func(ctx context.Context, cid string) error {
			if receipt.task == 0 || !configDigest.MatchString(cid) || recorded {
				return errWriteBlocked
			}
			e := q.transaction(ctx, func(tx *sql.Tx) error {
				s, e := storedExecutorSnapshot(ctx, tx, receipt.executor, true)
				if e != nil || s.Identity != before.Executor.Identity {
					return errPayloadChanged
				}
				m, e := q.runtimeMaterial(ctx, tx.QueryRowContext, s.Executor["runtime_connection_id"].(int64))
				if e != nil || !reflect.DeepEqual(m, before.Material) {
					return errPayloadChanged
				}
				r, e := tx.ExecContext(ctx, `UPDATE tasks SET payload=json_set(payload,'$.stack_submission.candidate_id',?) WHERE `+owned+` AND json_type(result,'$.mutation_started')='true' AND json_extract(result,'$.run_id')=? AND json_type(payload,'$.stack_submission.candidate_id') IS NULL AND json_extract(result,'$.stack_replica_intent.previous_container_id')<>?`, cid, c.ID, c.Owner, epoch(q.now()), run, cid)
				if e != nil {
					return e
				}
				n, e := r.RowsAffected()
				if e != nil || n != 1 {
					return errLeaseLost
				}
				return nil
			})
			recorded = e == nil
			return e
		})
		if err == nil && !recorded {
			err = errWriteBlocked
		}
		receipt.replicaSubmitted = err == nil && recorded
	}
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
	kind := "standalone"
	if p.replica {
		kind = "standalone_replica"
	}
	if ev.Recovery != "stack_config" || s["runtime_type"] != "portainer" || s["stack_type"] != kind || s["project_name"] != ref["stack_name"] || s["stack_name"] != ref["stack_name"] || !sameBindingJSON(s["stack_id"], ref["stack_id"]) || !sameBindingJSON(s["endpoint_id"], ref["endpoint_id"]) || str(s["stack_file"]) == "" {
		return errWriteBlocked
	}
	inv, _ := s["recovery_evidence"].(fields)
	members, _ := inv["services"].(fields)
	images, _ := ev.Configuration["current_services"].(fields)
	if len(members) != len(images) || str(inv["engine_id"]) == "" {
		return errWriteBlocked
	}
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
	var intent fields
	if p.replica {
		var saved string
		if e := tx.QueryRowContext(ctx, `SELECT json_extract(result,'$.stack_replica_intent') FROM tasks WHERE id=?`, c.ID).Scan(&saved); e != nil {
			return errWriteBlocked
		}
		intent, e = materialJSON(&saved)
		if e != nil || !sameBindingJSON(intent, ev.Configuration["replica_intent"]) {
			return errWriteBlocked
		}
		name := str(intent["service"])
		b, ok := now.Bindings[name]
		m, _ := members[name].(fields)
		restore, _ := s["replica_restore_secret"].(fields)
		pin, e := deployplan.ServiceImage(current[name], b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, "digest")
		if !ok || e != nil || pin != intent["approved_image"] || b.Reference != "tag" || targets[name] != current[name] || current[name] != intent["declared_image"] || intent["replica"] != "1" || inv["engine_id"] != intent["engine_id"] || str(m["image_id"]) != str(intent["previous_image_id"]) || !configDigest.MatchString(str(intent["previous_container_id"])) || str(restore["Id"]) != str(intent["previous_container_id"]) || restore["Image"] != m["image_id"] {
			return errWriteBlocked
		}
		targets[name] = pin
	}
	services := []fields{}
	for _, name := range slices.Sorted(maps.Keys(targets)) {
		status := "updated"
		if targets[name] == current[name] {
			status = "skipped"
		}
		services = append(services, fields{"service": name, "status": status, "from_version": current[name], "to_version": targets[name]})
	}
	sub := fields{"engine_id": inv["engine_id"], "owner": owner, "targets": targets, "digests": digests, "services": services}
	if p.replica {
		sub["replica_intent"] = intent
	}
	point, e := json.Marshal(sub)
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
