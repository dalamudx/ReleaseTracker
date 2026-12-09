package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/helmrelease"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/sshruntime"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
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

// TaskExecutorInfo extracts executor_id, runtime_type, mode, and action from a task payload.
func (q *Queue) TaskExecutorInfo(ctx context.Context, taskID int64) (executorID int64, runtimeType, mode, action string, err error) {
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
		runtimeType, mode, err = q.ExecutorRuntimeAndMode(ctx, executorID)
	}
	return executorID, runtimeType, mode, strings.TrimSpace(action), err
}

// EnqueueScheduledTrackers enqueues scheduled fetch tasks for enabled trackers whose check interval has elapsed.
func (q *Queue) EnqueueScheduledTrackers(ctx context.Context, now time.Time) (int, error) {
	rawInterval, err := q.SettingValue(ctx, "system.check_interval")
	if err != nil {
		return 0, err
	}
	intervalMinutes := 60
	if strings.TrimSpace(rawInterval) != "" {
		if parsed, err := strconv.Atoi(strings.TrimSpace(rawInterval)); err == nil {
			intervalMinutes = parsed
		}
	}
	if intervalMinutes <= 0 {
		return 0, nil
	}
	cutoff := float64(now.Add(-time.Duration(intervalMinutes)*time.Minute).UnixMicro()) / 1e6
	rows, err := q.db.QueryContext(ctx, `
		SELECT a.name
		FROM aggregate_trackers a
		WHERE a.enabled = 1
		  AND EXISTS (SELECT 1 FROM aggregate_tracker_sources s WHERE s.aggregate_tracker_id = a.id AND s.enabled = 1)
		  AND NOT EXISTS (
		      SELECT 1 FROM tasks t
		      WHERE t.kind = 'fetch' AND json_extract(t.payload, '$.tracker_name') = a.name
		        AND (t.state IN ('queued', 'running', 'retry_wait') OR t.updated_at >= ?)
		  )
		ORDER BY a.id ASC`, cutoff)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil && strings.TrimSpace(name) != "" {
			names = append(names, name)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	enqueued := 0
	for _, name := range names {
		if _, err := q.EnqueueFetch(ctx, FetchRequest{Tracker: name, Mode: "scheduled"}, now); err == nil {
			enqueued++
		}
	}
	return enqueued, nil
}

// MultiRuntimeReadinessProbe dispatches readiness and runtime health checks across all 6 supported runtimes.
func (q *Queue) MultiRuntimeReadinessProbe() readiness.Probe {
	stackProbe := q.StackDeploymentReadiness(rt.ReadStackNativeState)
	stackReplicaProbe := q.StackReplicaDeploymentReadiness(rt.ReadStackReplicaReplacements)
	sshProbe := q.SSHDeploymentReadiness(sshruntime.ReadOwnedNativeState)
	verifyManifest := source.ManifestMembership(q.DiscoverySource, nil)
	return func(ctx context.Context, executor, verification readiness.Object) (readiness.Object, error) {
		rtType := strings.ToLower(strings.TrimSpace(str(executor["runtime_type"])))
		ref, _ := executor["target_ref"].(readiness.Object)
		mode := strings.ToLower(strings.TrimSpace(str(ref["mode"])))
		switch rtType {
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
			switch v := executor["runtime_connection_id"].(type) {
			case int64:
				connID = v
			case float64:
				connID = int64(v)
			case json.Number:
				connID, _ = v.Int64()
			}
			if connID <= 0 {
				return nil, errors.New("missing kubernetes runtime_connection_id")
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
			return nil, errors.New("unsupported runtime_type for readiness probe")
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
	ok, err := q.Finish(ctx, c, comp)
	if err != nil {
		return err
	}
	if !ok || runID <= 0 {
		return nil
	}
	runStatus := "failed"
	switch state {
	case "succeeded":
		runStatus = "success"
	case "no_change", "skipped":
		runStatus = "skipped"
	}
	finished := q.now().Local().Format("2006-01-02T15:04:05.999999")
	_, err = q.db.ExecContext(ctx, `UPDATE executor_run_history SET status=?, finished_at=?, message=COALESCE(NULLIF(?, ''), message) WHERE id=? AND status IN ('queued','running') AND finished_at IS NULL`, runStatus, finished, msg, runID)
	return err
}
