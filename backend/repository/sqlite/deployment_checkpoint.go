package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"strconv"
)

var errWriteBlocked = errors.New("deployment_write_blocked")

// CheckpointDeploymentWrite records the point of no safe replay, not remote success. Until an adapter proves a narrower domain, retain the global mutation fence.
func (q *Queue) CheckpointDeploymentWrite(ctx context.Context, c Claim, run int64, ev deployplan.Evidence, baseline json.RawMessage) (DeploymentWrite, error) {
	return q.checkpointDeploymentWrite(ctx, c, run, ev, baseline, nil, nil)
}
func (q *Queue) checkpointDeploymentWrite(ctx context.Context, c Claim, run int64, ev deployplan.Evidence, baseline json.RawMessage, live *deployplan.HelmTakeoverLive, ssh *sshWritePoint) (DeploymentWrite, error) {
	return q.checkpointRuntimeWrite(ctx, c, run, ev, baseline, live, ssh, nil, nil)
}
func (q *Queue) checkpointRuntimeWrite(ctx context.Context, c Claim, run int64, ev deployplan.Evidence, baseline json.RawMessage, live *deployplan.HelmTakeoverLive, ssh *sshWritePoint, stack *stackWritePoint, saveSnapshot func(*sql.Tx, int64) error) (DeploymentWrite, error) {
	var receipt DeploymentWrite
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		if run <= 0 {
			return errRunActive
		}
		plan, e := verifyDeploymentApproval(ctx, tx, c, ev, epoch(q.now()))
		if e != nil {
			return e
		}
		raw := string(c.Payload)
		p, e := materialJSON(&raw)
		if e != nil {
			return e
		}
		num, ok := p["executor_id"].(json.Number)
		if !ok {
			return errWriteBlocked
		}
		id, e := num.Int64()
		if e != nil {
			return errWriteBlocked
		}
		var s deploymentSnapshot
		if ssh != nil {
			s, e = q.verifySSHWritePoint(ctx, tx, id, c, ev, ssh)
		} else {
			s, e = storedExecutorSnapshot(ctx, tx, id, p["manual"] == true)
		}
		if e != nil {
			return e
		}
		if p["config_identity"] != s.Identity {
			return errPayloadChanged
		}
		if saveSnapshot == nil && s.Executor["deployment_environment_type"] == "docker" && s.Connection["credential_id"] != nil {
			return errWriteBlocked
		}
		if objMode(s.Executor["target_ref"]) == "portainer_stack" {
			// Portainer deploys the entire Stack, even when the image diff names only one service.
			bound, err := q.queueServiceBindings(ctx, tx, id, c.ID, "portainer")
			if err != nil {
				return err
			}
			services, _ := ev.Configuration["current_services"].(fields)
			if stack == nil || !stack.replica && len(services) != len(bound) || stack.replica && (len(bound) != 1 || len(services) <= 1) {
				return errWriteBlocked
			}
			for name := range bound {
				if image, _ := services[name].(string); image == "" {
					return errWriteBlocked
				}
			}
		}
		switch p["manual"] {
		case false:
			if s.Executor["update_mode"] != "immediate" && s.Executor["update_mode"] != "maintenance_window" {
				return errSnapshotUnsupported
			}
			e = verifyAutomaticTargets(ctx, tx, p)
		case true:
			if p["selection_revision"] != json.Number(strconv.Itoa(selectionRulesVersion)) {
				return errStaleDesired
			}
			e = verifyLegacyManual(ctx, tx, p, c.ResourceKey)
		default:
			return errWriteBlocked
		}
		if e != nil {
			return e
		}
		health, ok := p["health_check"].(fields)
		if !ok {
			return errWriteBlocked
		}
		enabled, ok := health["readiness_enabled"].(bool)
		if !ok {
			return errWriteBlocked
		}
		if enabled || len(baseline) > 0 || objMode(s.Executor["target_ref"]) == "helm_release" {
			var b fields
			if json.Unmarshal(baseline, &b) != nil || len(b) == 0 || b["error"] != nil {
				return errWriteBlocked
			}

			if objMode(s.Executor["target_ref"]) == "helm_release" {
				if _, e = helmSubmittedDigest(p, b); e != nil {
					return e
				}
			}
		}
		if e = q.verifyHelmTakeover(ctx, tx, c.ID, id, plan, p, s, baseline, live); e != nil {
			return e
		}
		var private any
		if len(baseline) > 0 {
			private = string(baseline)
		}
		s.Executor["health_check"] = health
		conf, e := json.Marshal(s.Executor)
		if e != nil {
			return e
		}
		if stack != nil {
			if objMode(s.Executor["target_ref"]) != "portainer_stack" {
				return errWriteBlocked
			}
			if e = q.saveStackWritePoint(ctx, tx, id, run, c, ev, stack); e != nil {
				return e
			}
		}
		if saveSnapshot != nil {
			mode := objMode(s.Executor["target_ref"])
			kind := s.Executor["deployment_environment_type"]
			if !(kind == "kubernetes" && (mode == "kubernetes_workload" || mode == "helm_release")) && !((kind == "docker" || kind == "podman") && (mode == "container" || mode == "docker_compose")) {
				return errWriteBlocked
			}
			if e = saveSnapshot(tx, id); e != nil {
				return e
			}
		}
		resourceKey := "deployment-mutations"
		if ssh != nil {
			// Only the locked adapter checkpoint has verified the live engine against the saved owner.
			resourceKey = s.ResourceKey
		}
		receipt = DeploymentWrite{task: c.ID, run: run, executor: id, owner: c.Owner, config: string(conf), resourceKey: resourceKey}
		receipt.sameTagUpdate = ev.SameTagUpdate()
		clock := q.now()
		delay, err := q.deploymentWindowDelay(ctx, tx, c.ID, clock)
		if err != nil {
			return err
		}
		if delay != 0 {
			return errWriteBlocked
		}
		now := epoch(clock)
		r, e := tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.mutation_started',json('true')),resource_key=?,payload=CASE WHEN ? IS NULL THEN payload ELSE json_set(payload,'$.readiness_baseline',json(?)) END,updated_at=?
WHERE `+owned+` AND kind='deploy' AND approval_pending=0 AND json_type(result,'$.mutation_started')='false' AND json_extract(result,'$.run_id')=? AND json_type(payload,'$.readiness_baseline') IS NULL
AND EXISTS(SELECT 1 FROM task_attempts a WHERE a.task_id=tasks.id AND a.attempt=tasks.attempts AND a.owner=tasks.owner AND a.state='running' AND a.finished_at IS NULL)
AND EXISTS(SELECT 1 FROM executor_run_history r JOIN deployment_plans p ON p.executor_id=r.executor_id JOIN executors e ON e.id=r.executor_id JOIN deployment_environments rc ON rc.id=e.deployment_environment_id WHERE r.id=? AND r.status IN ('queued','running') AND r.finished_at IS NULL AND p.id=? AND p.state='approved' AND p.expires_at>? AND e.enabled=1 AND rc.enabled=1)
AND NOT EXISTS(SELECT 1 FROM settings WHERE key='restore.review_required')
AND NOT EXISTS(SELECT 1 FROM tasks active WHERE active.id!=tasks.id AND active.kind IN ('deploy','recover') AND ((active.state='running' AND active.owner IS NOT NULL) OR (active.state='needs_attention' AND COALESCE(json_extract(active.result,'$.mutation_started'),active.attempts>0)=1)) AND (json_extract(active.payload,'$.executor_id')=? OR `+mutationScopesConflict("active.resource_key", "?")+`))
AND NOT EXISTS(SELECT 1 FROM deployment_observations o JOIN tasks t ON t.id=o.task_id WHERE (o.state IN ('waiting','finalizing') OR (o.state='blocked' AND t.state='needs_attention')) AND (o.executor_id=? OR `+mutationScopesConflict("'deployment-mutations:'||o.resource_scope", "?")+`))`, resourceKey, private, private, now, c.ID, c.Owner, now, run, run, plan, now, id, resourceKey, id, resourceKey)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e == nil && n != 1 {
			return errWriteBlocked
		}
		if e == nil && ssh != nil {
			e = q.saveSSHWritePoint(ctx, tx, c, id, run, ssh.payload)
		}
		return e
	})
	if err != nil {
		return DeploymentWrite{}, err
	}
	return receipt, nil
}
