package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/helmrelease"
	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

// HasActiveTasks reports whether any leased task is currently executing in SQLite.
// When allowFetch is true, only mutation tasks (deploy, recover) block maintenance/restore.
func (q *Queue) HasActiveTasks(ctx context.Context, allowFetch bool) (bool, error) {
	query := `SELECT COUNT(*) FROM tasks WHERE state='running' AND owner IS NOT NULL`
	if allowFetch {
		query = `SELECT COUNT(*) FROM tasks WHERE kind IN ('deploy','recover') AND state='running' AND owner IS NOT NULL`
	}
	var cnt int
	if err := q.db.QueryRowContext(ctx, query).Scan(&cnt); err != nil {
		return false, err
	}
	return cnt > 0, nil
}

// TaskExecutorInfo extracts executor_id, deployment_environment_type, mode, and action from a task payload.
func (q *Queue) TaskExecutorInfo(ctx context.Context, taskID int64) (executorID int64, deploymentEnvironmentType, mode, action string, err error) {
	var payloadRaw string
	if err = q.db.QueryRowContext(ctx, `SELECT payload FROM tasks WHERE id=?`, taskID).Scan(&payloadRaw); err != nil {
		return 0, "", "", "", err
	}
	var payload map[string]any
	_ = json.Unmarshal([]byte(payloadRaw), &payload)
	if v, ok := payload["executor_id"].(float64); ok {
		executorID = int64(v)
	}
	action, _ = payload["action"].(string)
	if executorID > 0 {
		deploymentEnvironmentType, mode, err = q.ExecutorEnvironmentTypeAndMode(ctx, executorID)
	}
	return executorID, deploymentEnvironmentType, mode, strings.TrimSpace(action), err
}

// EnqueueScheduledTrackers enqueues scheduled fetch tasks for enabled trackers whose check interval has elapsed.
func (q *Queue) EnqueueScheduledTrackers(ctx context.Context, now time.Time) (int, error) {
	rows, err := q.db.QueryContext(ctx, `
		SELECT a.name
		FROM aggregate_trackers a
		LEFT JOIN trackers cfg ON cfg.name=a.name AND cfg.repo IS NULL AND cfg.project IS NULL AND cfg.instance IS NULL
		    AND cfg.chart IS NULL AND cfg.image IS NULL AND cfg.registry IS NULL
		LEFT JOIN tracker_status s ON s.name=a.name
		WHERE a.enabled = 1
		  AND COALESCE(cfg.interval,60)>0
		  AND COALESCE(unixepoch(s.last_check,'utc'),0) <= ? - 60*COALESCE(cfg.interval,60)
		  AND EXISTS (SELECT 1 FROM aggregate_tracker_sources s WHERE s.aggregate_tracker_id = a.id AND s.enabled = 1)
		  AND NOT EXISTS (
		      SELECT 1 FROM tasks t
		      WHERE t.kind='fetch' AND t.resource_key='tracker:'||a.id
		        AND (t.state IN ('queued','running','retry_wait') OR t.updated_at > ? - 60*COALESCE(cfg.interval,60))
		  )
		ORDER BY a.id`, epoch(now), epoch(now))
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return 0, err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	enqueued := 0
	var firstErr error
	for _, name := range names {
		if _, err := q.EnqueueFetch(ctx, FetchRequest{Tracker: name, Mode: "scheduled"}, now); err == nil {
			enqueued++
		} else if firstErr == nil {
			firstErr = err
		}
	}
	return enqueued, firstErr
}

// MultiRuntimeReadinessProbe dispatches readiness and runtime health checks across all 6 supported runtimes.
func (q *Queue) MultiRuntimeReadinessProbe() readiness.Probe {
	stackProbe := q.StackDeploymentReadiness(rt.ReadStackNativeState)
	stackReplicaProbe := q.StackReplicaDeploymentReadiness(rt.ReadStackReplicaReplacements)
	sshProbe := q.SSHDeploymentReadiness(sshruntime.ReadOwnedNativeState)
	verifyManifest := source.ManifestMembership(q.DiscoverySource, &q.Outbound)
	return func(ctx context.Context, executor, verification readiness.Object) (readiness.Object, error) {
		envType := strings.ToLower(strings.TrimSpace(str(executor["deployment_environment_type"])))
		ref, _ := executor["target_ref"].(readiness.Object)
		mode := strings.ToLower(strings.TrimSpace(str(ref["mode"])))
		switch envType {
		case "docker", "podman":
			if mode == "docker_compose" || mode == "podman_compose" {
				return q.composeDeploymentReadiness(ctx, executor, verification)
			}
			return q.dockerDeploymentReadiness(ctx, executor, verification)
		case "portainer":
			if rc, _ := verification["readiness_context"].(readiness.Object); rc != nil && rc["replica_intent"] != nil {
				return stackReplicaProbe(ctx, executor, verification)
			}
			return stackProbe(ctx, executor, verification)
		case "ssh":
			return sshProbe(ctx, executor, verification)
		case "kubernetes":
			var connID int64
			switch v := executor["deployment_environment_id"].(type) {
			case int64:
				connID = v
			case float64:
				connID = int64(v)
			case json.Number:
				connID, _ = v.Int64()
			}
			if connID <= 0 {
				return nil, errors.New("missing kubernetes deployment_environment_id")
			}
			mat, err := q.RuntimeMaterial(ctx, connID)
			if err != nil {
				return nil, err
			}
			if mode == "helm_release" {
				return helmrelease.DeploymentReadiness(ctx, mat, executor, verification)
			}
			kube, err := rt.NewKubernetes(mat)
			if err != nil {
				return nil, err
			}
			defer kube.Close()
			return kube.DeploymentReadiness(verifyManifest)(ctx, executor, verification)
		default:
			return nil, errors.New("unsupported deployment_environment_type for readiness probe")
		}
	}
}

// MutationStarted reports whether a durable mutation checkpoint was recorded before an error occurred.
func (w DeploymentWrite) MutationStarted() bool { return w.task > 0 }

// FailClaimedTask marks a claimed task failed when an unrecoverable dispatch error occurs.
func (q *Queue) FailClaimedTask(ctx context.Context, c Claim, code string) error {
	_, err := q.Finish(ctx, c, Completion{State: "failed", Code: &code})
	return err
}

// FinishDeploymentRun settles a claimed deployment task and closes its prepared executor_run_history row.
func (q *Queue) FinishDeploymentRun(ctx context.Context, c Claim, runID int64, state, code, msg string) error {
	comp := Completion{State: state}
	if code != "" {
		comp.Code = &code
	}
	if msg != "" {
		comp.Message = &msg
	}
	if runID <= 0 {
		return errors.New("invalid deployment run")
	}
	_, err := q.finish(ctx, c, comp, runID)
	return err
}
