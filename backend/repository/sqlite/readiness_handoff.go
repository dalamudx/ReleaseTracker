package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"math"
	"reflect"
	"strconv"
	"strings"
)

// DeploymentWrite is opaque to adapters. Possessing a receipt is not proof that the remote operation succeeded.
type DeploymentWrite struct {
	task, run, executor int64
	owner, config       string
	resourceKey         string
	replicaSubmitted    bool
	composeSubmitted    bool
	sameTagUpdate       bool
	dockerCandidate     string
	podmanLineage       fields
	dockerMaterial      [32]byte
}

func (DeploymentWrite) String() string     { return "private deployment write receipt" }
func (w DeploymentWrite) GoString() string { return w.String() }

// Submission is supplied after the adapter confirms submission, never for an ambiguous timeout. It is not a health verdict.
type Submission struct {
	Target                 map[string]any
	Diagnostics            map[string]any
	FromVersion, ToVersion *string
}

func (q *Queue) HandoffReadiness(ctx context.Context, w DeploymentWrite, sub Submission) error {
	var point, row fields
	var dockerMaterial deployenv.Material
	if w.composeSubmitted {
		var e error
		point, row, dockerMaterial, e = q.composeNativeRead(ctx, w.task, w.executor, w.run)
		if e != nil {
			return e
		}
	}
	if w.dockerCandidate != "" {
		var e error
		point, row, dockerMaterial, e = q.dockerHandoff(ctx, w)
		if e != nil {
			return e
		}
	}
	return q.transaction(ctx, func(tx *sql.Tx) error {
		var payload, startedAt string
		now := q.now()
		stamp := epoch(now)
		e := tx.QueryRowContext(ctx, `SELECT t.payload,r.started_at FROM tasks t JOIN executor_run_history r ON r.id=json_extract(t.result,'$.run_id') JOIN task_attempts a ON a.task_id=t.id AND a.attempt=t.attempts AND a.owner=t.owner WHERE t.id=? AND t.resource_key=? AND t.kind='deploy' AND t.state='running' AND t.owner=? AND t.lease_until>? AND json_type(t.result,'$.mutation_started')='true' AND r.id=? AND r.executor_id=? AND r.status IN ('queued','running') AND r.finished_at IS NULL AND a.state='running' AND a.finished_at IS NULL`, w.task, w.resourceKey, w.owner, stamp, w.run, w.executor).Scan(&payload, &startedAt)
		if errors.Is(e, sql.ErrNoRows) {
			return errLeaseLost
		}
		if e != nil {
			return e
		}
		p, e := materialJSON(&payload)
		if e != nil {
			return e
		}
		baseline, _ := p["readiness_baseline"].(fields)
		conf, e := materialJSON(&w.config)
		if e != nil {
			return e
		}
		profile, _ := conf["health_check"].(fields)
		enabled, ok := profile["readiness_enabled"].(bool)
		if !ok || enabled && len(baseline) == 0 {
			return errWriteBlocked
		}
		target := sub.Target
		if ref, _ := conf["target_ref"].(fields); ref["mode"] == "helm_release" {
			// Preserve the released projection for handback, but do not attach an old remote receipt to a rebound executor.
			current, e := storedExecutorSnapshot(ctx, tx, w.executor, p["manual"] == true)
			if e != nil {
				return e
			}
			if current.Identity != p["config_identity"] {
				return errPayloadChanged
			}
			v := helmReceipt(target)
			if _, e = tx.ExecContext(ctx, `UPDATE executors SET target_ref=json_set(target_ref,'$.chart_version',?,'$.chart_digest',?,'$.chart_revision',?,'$.app_version',?) WHERE id=?`, v.Version, v.Digest, v.Revision, str(target["app_version"]), w.executor); e != nil {
				return e
			}
			if e := validateHelmReceipt(p, baseline, target); e != nil {
				return e
			}
		}
		if (p["podman_submission"] != nil) != (w.podmanLineage != nil) || p["podman_submission"] != nil && p["docker_submission"] != nil {
			return errWriteBlocked
		}
		group := p["docker_compose_submission"]
		if v := p["podman_compose_submission"]; v != nil {
			if group != nil {
				return errWriteBlocked
			}
			group = v
		}
		if w.composeSubmitted != (group != nil) {
			return errWriteBlocked
		}
		if submitted := group; submitted != nil {
			if !w.composeSubmitted || !reflect.DeepEqual(submitted, point) || baseline["kind"] != "docker_compose" {
				return errWriteBlocked
			}
			fresh, m, e := q.composeObservationPoint(ctx, tx, w.task, w.executor, w.run)
			if e != nil {
				return e
			}
			if !reflect.DeepEqual(fresh, point) || !reflect.DeepEqual(m, dockerMaterial) {
				return errPayloadChanged
			}
			if m.Kind == "podman" {
				if e := advancePodmanCompose(ctx, tx, w.executor, w.run, point, stamp); e != nil {
					return e
				}
			}
			target = row
			sub = Submission{Diagnostics: fields{"readiness_context": point}}
		}
		key := "docker_submission"
		if w.podmanLineage != nil {
			key = "podman_submission"
		}
		if submitted, ok := p[key].(fields); ok {
			if w.dockerCandidate == "" || !reflect.DeepEqual(point, submitted) {
				return errWriteBlocked
			}
			s, e := storedExecutorSnapshot(ctx, tx, w.executor, true)
			if e != nil || s.Identity != p["config_identity"] {
				return errPayloadChanged
			}
			m, e := q.runtimeMaterial(ctx, tx.QueryRowContext, s.Executor["deployment_environment_id"].(int64))
			if e != nil || !reflect.DeepEqual(m, dockerMaterial) {
				return errPayloadChanged
			}
			var raw string
			if e = tx.QueryRowContext(ctx, `SELECT target_ref FROM executors WHERE id=?`, w.executor).Scan(&raw); e != nil {
				return e
			}
			ref, e := materialJSON(&raw)
			if e != nil || !sameBindingJSON(ref, point["original_ref"]) {
				return errPayloadChanged
			}
			if w.podmanLineage != nil {
				if e = checkPodmanWriteBinding(ctx, tx, w.executor, w.podmanLineage); e != nil {
					return e
				}
				gen, e := w.podmanLineage["generation"].(json.Number).Int64()
				if e != nil {
					return e
				}
				if e = advancePodmanMember(ctx, tx, w.executor, w.run, gen, w.dockerCandidate, "managed", stamp); e != nil {
					return e
				}
			}
			if _, e = tx.ExecContext(ctx, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_id',?) WHERE id=?`, w.dockerCandidate, w.executor); e != nil {
				return e
			}
			if str(ref["container_name"]) == "" {
				conf["target_ref"].(fields)["container_id"] = w.dockerCandidate
				b, e := json.Marshal(conf)
				if e != nil {
					return e
				}
				w.config = string(b)
			}
			target = fields{"kind": "container", "containers": fields{"container": []any{row}}}
			to := str(point["target"])
			sub.ToVersion = &to
			sub.Diagnostics = fields{"readiness_context": point}
			sub.FromVersion = nil
			rows, _ := baseline["containers"].(fields)
			if old, _ := rows["container"].([]any); len(old) == 1 {
				member, _ := old[0].(fields)
				from := str(member["image"])
				sub.FromVersion = &from
			}
		}
		if len(target) == 0 {
			target = fields{"capture_error": true}
		}
		diagnostics := fields{}
		for k, v := range sub.Diagnostics {
			diagnostics[k] = v
		}
		if objMode(conf["target_ref"]) == "portainer_stack" {
			point, _ := p["stack_submission"].(fields)
			if baseline["kind"] != "portainer_stack" || point == nil {
				return errWriteBlocked
			}
			if point["replica_intent"] != nil && (!w.replicaSubmitted || len(stackCandidateIDs(point)) == 0) {
				return errWriteBlocked
			}
			// Only the checkpoint can name the submitted images; the acknowledgement is not native evidence.
			target = baseline
			diagnostics = fields{"services": point["services"], "readiness_context": point}
		}
		if ref, _ := conf["target_ref"].(fields); ref["mode"] == "ssh_compose" {
			snapshot, e := q.sshSubmittedSnapshot(ctx, tx, w.task, w.run, w.executor)
			if e != nil {
				return e
			}
			if baseline["kind"] != "ssh_compose" || diagnostics["readiness_context"] == nil {
				return errWriteBlocked
			}
			diagnostics["snapshot_id"] = snapshot
			if len(sub.Target) == 0 {
				target = baseline
			}
		}
		if w.sameTagUpdate {
			diagnostics["same_tag_update"] = true
		}
		// A confirmed submission still needs the binding transitions above, even without a probe.
		if !enabled {
			const msg = "Deployment submitted; readiness disabled"
			run := runSettlement{
				run: w.run, executor: w.executor, start: startedAt, status: "success", message: msg,
				from: stringValueOrNil(sub.FromVersion), to: stringValueOrNil(sub.ToVersion), cfg: conf, diagnostics: diagnostics,
				health: fields{"performed": false, "outcome": "not_checked"},
			}
			if e := run.save(ctx, tx, now); e != nil {
				return e
			}
			if id := diagnostics["snapshot_id"]; objMode(conf["target_ref"]) == "ssh_compose" {
				if _, e := tx.ExecContext(ctx, `UPDATE executor_snapshots SET locked=0,updated_at=? WHERE id=? AND executor_id=? AND executor_run_id=? AND locked=1`, now.Local().Format("2006-01-02T15:04:05.999999"), id, w.executor, w.run); e != nil {
					return e
				}
			}
			var result string
			e := tx.QueryRowContext(ctx, `UPDATE tasks SET state='succeeded',owner=NULL,lease_until=NULL,error_code=NULL,message=?,updated_at=?,
				result=json_set(result,'$.mutation_complete',json('true'),'$.phase','completed','$.health_check',json('{"performed":false,"outcome":"not_checked"}'),'$.baseline_status','pending','$.baseline_next_attempt',?)
				WHERE `+owned+` RETURNING result`, msg, stamp, stamp, w.task, w.owner, epoch(q.now())).Scan(&result)
			if e != nil {
				return e
			}
			res, e := tx.ExecContext(ctx, `UPDATE task_attempts SET state='succeeded',result=?,message=?,finished_at=? WHERE task_id=? AND owner=? AND state='running' AND finished_at IS NULL`, result, msg, stamp, w.task, w.owner)
			if e != nil {
				return e
			}
			if n, e := res.RowsAffected(); e != nil || n != 1 {
				return errRunActive
			}
			return nil
		}
		timeout, _ := profile["readiness_timeout_seconds"].(json.Number)
		seconds, e := timeout.Int64()
		if e != nil || seconds < 1 || seconds > 86400 {
			return errWriteBlocked
		}
		var value string
		e = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key='system.readiness_pull_grace_seconds'`).Scan(&value)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		grace := 1800
		value = strings.TrimSpace(value)
		if value != "" && strings.Trim(value, "0123456789") == "" {
			if v, e := strconv.Atoi(value); e == nil && v <= 3600 {
				grace = v
			}
		}
		start, _, e := legacyTime(startedAt)
		if e != nil {
			return errRunActive
		}

		pending := fields{"outcome": "pending", "services": []any{}, "elapsed_seconds": 0, "strategy": "runtime_native", "performed": true}
		diagnostics["health_check"] = pending
		services := diagnostics["services"]
		if services == nil {
			services = []any{}
		}
		readCtx := diagnostics["readiness_context"]
		if readCtx == nil {
			readCtx = fields{}
		}
		verified := fields{"baseline": baseline, "pull_grace_seconds": grace, "submitted_at": stamp, "observe_pod_stability": true, "target": target, "run_id": w.run, "diagnostics": diagnostics, "services": services, "from_version": sub.FromVersion, "to_version": sub.ToVersion, "readiness_context": readCtx, "update_duration_seconds": math.Max(0, math.RoundToEven(now.Sub(start).Seconds()*10)/10), "target_digests": readinessDigests(p)}
		verification, e := json.Marshal(verified)
		if e != nil {
			return e
		}
		final, e := json.Marshal(fields{"status": "success", "from_version": sub.FromVersion, "to_version": sub.ToVersion, "diagnostics": diagnostics})
		if e != nil {
			return e
		}
		diag, _ := json.Marshal(diagnostics)
		health, _ := json.Marshal(pending)
		scope := "*"
		if provenResource.MatchString(w.resourceKey) {
			scope = strings.TrimPrefix(w.resourceKey, "deployment-mutations:")
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, w.task, w.run, w.executor, scope, w.config, string(verification), string(final), stamp, stamp+float64(seconds), stamp)
		if e != nil {
			return e
		}
		date := now.Local().Format("2006-01-02T15:04:05.999999")
		if _, e = tx.ExecContext(ctx, `INSERT INTO executor_status(executor_id,last_result,last_run_at,updated_at) VALUES(?,'health_checking',?,?) ON CONFLICT(executor_id) DO UPDATE SET last_result='health_checking',last_error=NULL,updated_at=excluded.updated_at`, w.executor, date, date); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE executor_run_history SET status='health_checking',from_version=?,to_version=?,message='Update submitted; waiting for readiness',diagnostics=? WHERE id=?`, sub.FromVersion, sub.ToVersion, string(diag), w.run); e != nil {
			return e
		}
		r, e := tx.ExecContext(ctx, `UPDATE tasks SET owner=NULL,lease_until=NULL,resource_key=?,result=json_set(result,'$.phase','health_checking','$.health_check',json(?),'$.mutation_complete',json('true')),updated_at=? WHERE `+owned, "readiness:"+strconv.FormatInt(w.task, 10), string(health), stamp, w.task, w.owner, epoch(q.now()))
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e == nil && n != 1 {
			return errLeaseLost
		}
		return e
	})
}
func readinessDigests(p fields) map[string]string {
	out := map[string]string{}
	bindings, _ := p["policy_bindings"].([]any)
	targets, _ := p["targets"].([]any)
	for _, raw := range bindings {
		b, _ := raw.(fields)
		service, _ := b["service"].(string)
		if service == "" {
			continue
		}
		for _, r := range targets {
			t, _ := r.(fields)
			v, _ := t["target"].([]any)
			if len(v) != 2 || b["tracker_source_id"] != t["source_id"] || b["channel_name"] != t["channel"] || b["deploy_alias"] != t["deploy_alias"] {
				continue
			}
			if d, ok := v[1].(string); ok && imageSHA256.MatchString(d) {
				out[service] = d
			}
		}
	}
	return out
}
