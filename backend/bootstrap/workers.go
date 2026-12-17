package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/task"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/helmrelease"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/outboundhttp"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
	"github.com/dalamudx/ReleaseTracker/backend/internal/worker"
	"github.com/dalamudx/ReleaseTracker/backend/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/notifications"
)

// workerHost owns the background loops drained during shutdown and online restore.
type workerHost struct {
	queue     *sqlite.Queue
	backup    *sqlite.InstanceBackup
	clients   *runtimeClients
	deliverer notifications.Deliverer
	logger    *slog.Logger
	now       func() time.Time

	warnMu   sync.Mutex
	lastWarn map[string]time.Time
	paused   atomic.Bool
	inFlight atomic.Int64

	mu         sync.Mutex
	cancel     context.CancelFunc
	taskCancel context.CancelFunc
	wg         sync.WaitGroup
	started    bool
}

func newWorkerHost(q *sqlite.Queue, bk *sqlite.InstanceBackup, rc *runtimeClients, del notifications.Deliverer, logger *slog.Logger, nowFn func() time.Time) *workerHost {
	if nowFn == nil {
		nowFn = time.Now
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &workerHost{
		queue:     q,
		backup:    bk,
		clients:   rc,
		deliverer: del,
		logger:    logger,
		lastWarn:  make(map[string]time.Time),
		now:       nowFn,
	}
}

// Start launches the background loops once.
func (h *workerHost) Start(parent context.Context) {
	h.mu.Lock()
	if h.started {
		h.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	h.cancel = cancel
	h.started = true
	h.mu.Unlock()

	outbox := &notifications.OutboxWorker{
		Store:     h.queue,
		Deliverer: h.deliverer,
		Clock:     func() float64 { return float64(h.now().UnixNano()) / 1e9 },
	}
	probe := h.queue.MultiRuntimeReadinessProbe()

	// 1. task_queue daemon (fetch, deploy, recover with lease/heartbeat/concurrency enforcement)
	h.spawn(ctx, "task_queue", func(c context.Context) {
		h.runTaskQueueLoop(c)
	})

	// 2. Run global maintenance on the first scheduler tick and hourly thereafter.
	h.spawn(ctx, "scheduler", func(c context.Context) {
		var nextCleanup time.Time
		h.runTickerLoop(c, 30*time.Second, func(tc context.Context) {
			now := h.now()
			_, err := h.queue.EnqueueScheduledTrackers(tc, now)
			h.workerError("schedule_trackers", err)
			h.runScheduledBackupIfDue(tc, now)
			if !now.Before(nextCleanup) {
				h.cleanupHistory(tc)
				nextCleanup = now.Add(time.Hour)
			}
		})
	})

	// 3. Dispatch automatic deployments.
	h.spawn(ctx, "executor_scheduler", func(c context.Context) {
		h.runTickerLoop(c, 5*time.Second, func(tc context.Context) {
			_, err := h.queue.DispatchDesired(tc, h.now())
			h.workerError("dispatch_desired", err)
		})
	})

	// 4. readiness daemon (convergence observation and finalization)
	h.spawn(ctx, "readiness", func(c context.Context) {
		h.runTickerLoop(c, 2*time.Second, func(tc context.Context) {
			h.runBatch(tc, "observe_readiness", func(ctx context.Context) (bool, error) {
				return h.queue.ObserveReadiness(ctx, probe)
			})
			h.runBatch(tc, "finalize_readiness", h.queue.FinalizeReadiness)
		})
	})

	// A slow post-deployment read must not delay other readiness observations.
	h.spawn(ctx, "deployment_baseline", func(c context.Context) {
		read := planEvidenceReader(h.queue, h.clients)
		h.runTickerLoop(c, 5*time.Second, func(tc context.Context) {
			_, err := h.queue.RefreshBaseline(tc, read)
			h.workerError("refresh_baseline", err)
		})
	})
	// 5. runtime_health_watch daemon (post-deployment runtime health watch)
	h.spawn(ctx, "runtime_health_watch", func(c context.Context) {
		h.runTickerLoop(c, 10*time.Second, func(tc context.Context) {
			_, err := h.queue.InspectRuntimeHealth(tc, probe)
			h.workerError("inspect_health", err)
		})
	})

	// 6. repository_webhook_scheduler daemon (inbound webhook receipt fetch dispatch)
	h.spawn(ctx, "repository_webhook_scheduler", func(c context.Context) {
		h.runTickerLoop(c, 2*time.Second, func(tc context.Context) {
			_, err := h.queue.DispatchWebhookFetch(tc, h.now())
			h.workerError("dispatch_webhook", err)
		})
	})

	// 7. notification_outbox daemon (executor intent expansion + delivery)
	h.spawn(ctx, "notification_outbox", func(c context.Context) {
		h.workerError("recover_sending", h.queue.RecoverExecutorSending(c, float64(h.now().UnixNano())/1e9, notifications.MaxAttempts))
		h.runTickerLoop(c, 2*time.Second, func(tc context.Context) {
			h.runBatch(tc, "expand_executor", outbox.ExpandOneExecutorIntent)
			h.runBatch(tc, "deliver_executor", outbox.DeliverOneExecutor)
		})
	})

	// 8. release_notification_outbox daemon (release/system alert delivery)
	h.spawn(ctx, "release_notification_outbox", func(c context.Context) {
		h.runTickerLoop(c, 2*time.Second, func(tc context.Context) {
			h.runBatch(tc, "deliver_release", outbox.DeliverOneRelease)
		})
	})

	// 9. admission_notification_outbox daemon (approval/admission event expansion + delivery)
	h.spawn(ctx, "admission_notification_outbox", func(c context.Context) {
		h.runTickerLoop(c, 2*time.Second, func(tc context.Context) {
			h.runBatch(tc, "expand_admission", outbox.ExpandOneAdmissionEvent)
			h.runBatch(tc, "deliver_admission", outbox.DeliverOneAdmission)
		})
	})
}

func (h *workerHost) cleanupHistory(ctx context.Context) {
	now := h.now()
	_, err := h.queue.CleanupReleaseHistory(ctx, nil, false)
	h.workerError("cleanup_releases", err)
	_, err = h.queue.CleanupSnapshotHistory(ctx)
	h.workerError("cleanup_snapshots", err)
	_, err = h.queue.PruneFetchRuns(ctx, 30, 500, now)
	h.workerError("prune_fetches", err)
	_, err = h.queue.PruneOldExecutorRuns(ctx, 90, now)
	h.workerError("prune_runs", err)
}

func (h *workerHost) runBatch(ctx context.Context, operation string, next func(context.Context) (bool, error)) {
	for i := 0; i < 8 && ctx.Err() == nil; i++ {
		worked, err := next(ctx)
		if err != nil || !worked {
			h.workerError(operation, err)
			return
		}
	}
}

// Remote errors may include credentials or request URLs. Log only the operation and type.
func (h *workerHost) workerError(operation string, err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	now := h.now()
	h.warnMu.Lock()
	last, ok := h.lastWarn[operation]
	if ok && now.Sub(last) < time.Minute {
		h.warnMu.Unlock()
		return
	}
	h.lastWarn[operation] = now
	h.warnMu.Unlock()
	h.logger.Warn("worker.failed", "operation", operation, "error_type", fmt.Sprintf("%T", err))
}
func (h *workerHost) spawn(ctx context.Context, name string, fn func(context.Context)) {
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		fn(ctx)
	}()
}

func (h *workerHost) runTickerLoop(ctx context.Context, interval time.Duration, tick func(context.Context)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if h.paused.Load() || ctx.Err() != nil {
				continue
			}
			h.inFlight.Add(1)
			tick(ctx)
			h.inFlight.Add(-1)
		}
	}
}

func (h *workerHost) runScheduledBackupIfDue(ctx context.Context, now time.Time) {
	if h.backup == nil {
		return
	}
	intervalHours, _, err := h.backup.BackupOptions(ctx)
	h.workerError("backup_options", err)
	if err != nil || intervalHours <= 0 {
		return
	}
	latest, ok := h.backup.LatestArchiveTime()
	if ok && float64(now.Unix())-latest < float64(intervalHours)*3600 {
		return
	}
	_, err = h.backup.Create(ctx, nil, true)
	h.workerError("backup_create", err)
}

func (h *workerHost) runTaskQueueLoop(ctx context.Context) {
	handlers := map[string]worker.Handler{
		"fetch":   h.wrapTask(worker.FetchHandler(h.queue, fetch.Execute(h.queue, source.ReleaseReader(&h.queue.Outbound)))),
		"deploy":  h.wrapTask(h.handleDeployTask),
		"recover": h.wrapTask(h.handleRecoverTask),
	}
	for ctx.Err() == nil {
		if h.paused.Load() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		runCtx, runCancel := context.WithCancel(ctx)
		h.mu.Lock()
		if h.paused.Load() {
			h.mu.Unlock()
			runCancel()
			continue
		}
		h.taskCancel = runCancel
		h.mu.Unlock()
		err := worker.Run(runCtx, h.queue, handlers)
		h.mu.Lock()
		h.taskCancel = nil
		h.mu.Unlock()
		runCancel()
		if err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			h.workerError("task_queue_restart", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

func (h *workerHost) wrapTask(fn worker.Handler) worker.Handler {
	return func(ctx context.Context, c task.Claim) error {
		h.inFlight.Add(1)
		defer h.inFlight.Add(-1)
		return fn(ctx, c)
	}
}

func (h *workerHost) handleDeployTask(ctx context.Context, c task.Claim) error {
	execID, envType, mode, _, err := h.queue.TaskExecutorInfo(ctx, c.ID)
	if err != nil || execID <= 0 {
		return h.queue.FailClaimedTask(ctx, c, "executor_missing")
	}
	planRead := planEvidenceReader(h.queue, h.clients)
	ev, err := planRead(ctx, execID, c.ID)
	if err != nil {
		return h.queue.AdmissionReadFailed(ctx, c, err)
	}
	plan, err := h.queue.StageDeployment(ctx, c, ev)
	if err != nil || plan == nil {
		if err != nil {
			return h.queue.FailClaimedTask(ctx, c, "stage_failed")
		}
		return nil
	}
	// Approval-gated or blocked plans are parked by StageDeployment; do not start an attempt.
	if plan.State != "approved" {
		return nil
	}
	if _, err := h.queue.VerifyDeploymentApproval(ctx, c, ev); err != nil {
		h.workerError("verify_approval", err)
		return h.queue.FailClaimedTask(ctx, c, "approval_verification_failed")
	}
	if n, err := h.queue.StartAttempt(ctx, c); err != nil || n <= 0 {
		return err
	}
	runID, err := h.queue.PrepareDeploymentRun(ctx, c, ev)
	if err != nil || runID <= 0 {
		return h.queue.FailClaimedTask(ctx, c, "run_prepare_failed")
	}
	var w sqlite.DeploymentWrite
	var sub sqlite.Submission
	var sshRes deployplan.SSHDeploymentResult
	switch envType {
	case "portainer":
		if ev.Configuration != nil && ev.Configuration["replica_intent"] != nil {
			w, err = h.queue.SubmitStackReplica(ctx, c, runID, runtimeprobe.SubmitStackReplica)
		} else {
			w, err = h.queue.SubmitStackDeployment(ctx, c, runID, runtimeprobe.SubmitStackDeployment)
		}
	case "docker":
		if mode == "docker_compose" {
			w, err = h.queue.SubmitDockerCompose(ctx, c, runID, runtimeprobe.SubmitDockerCompose)
		} else {
			w, err = h.queue.SubmitDockerContainer(ctx, c, runID, runtimeprobe.SubmitDockerContainer)
		}
	case "podman":
		if mode == "podman_compose" || mode == "docker_compose" {
			w, err = h.queue.SubmitPodmanCompose(ctx, c, runID, runtimeprobe.SubmitPodmanCompose)
		} else {
			w, err = h.queue.SubmitPodmanContainer(ctx, c, runID, runtimeprobe.SubmitPodmanContainer)
		}
	case "ssh":
		w, sshRes, err = h.queue.SubmitSSHDeployment(ctx, c, runID, sshruntime.ApplyOwnedDeployment)
	case "kubernetes":
		if mode == "helm_release" {
			w, sub, err = h.queue.SubmitHelmDeployment(ctx, c, runID, nil)
		} else {
			w, sub, err = h.queue.SubmitKubeDeployment(ctx, c, runID, source.ManifestMembership(h.queue.DiscoverySource, &h.queue.Outbound))
		}
	default:
		return h.queue.FinishDeploymentRun(ctx, c, runID, "failed", "unsupported_runtime", "Unsupported deployment environment type")
	}
	if err != nil {
		if w.MutationStarted() {
			return h.queue.FinishDeploymentRun(ctx, c, runID, "needs_attention", "", "Deployment mutation started before error; verification required")
		}
		return h.queue.FinishDeploymentRun(ctx, c, runID, "failed", deploymentFailureCode(mode, err), "")
	}
	if envType == "ssh" {
		if sshRes.Skipped {
			return h.queue.FinishDeploymentRun(ctx, c, runID, "no_change", "", "SSH compose target already matches desired image")
		}
		sub = sshSubmissionFromResult(sshRes)
	}
	if err := h.queue.HandoffReadiness(ctx, w, sub); err != nil {
		return h.queue.FinishDeploymentRun(ctx, c, runID, "needs_attention", "", "Readiness handoff failed after submission")
	}
	return nil
}

// Persist only known failure codes, never raw errors containing signed URLs or runtime details.
func deploymentFailureCode(mode string, err error) string {
	if mode == "helm_release" {
		if errors.Is(err, outboundhttp.ErrDestination) {
			return "outbound_address_rejected"
		}
		var failure *source.HTTPFailure
		if errors.As(err, &failure) {
			return fmt.Sprintf("upstream_http_%d", failure.Status)
		}
		switch err.Error() {
		case "helm_chart_digest_mismatch", "helm_chart_archive_digest_mismatch", "helm_chart_index_digest_mismatch", "helm_chart_digest_not_verified":
			return "helm_chart_digest_mismatch"
		case "helm_chart_not_found", "helm_chart_url_missing", "helm_chart_version_not_found", "empty_helm_archive":
			return "helm_chart_unavailable"
		}
	}
	return "deploy_failed"
}

func sshSubmissionFromResult(res deployplan.SSHDeploymentResult) sqlite.Submission {
	diagServices := []any{}
	var firstFrom, firstTo string
	if rawServices, ok := res.Plan["services"].([]any); ok {
		for _, item := range rawServices {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			svc, _ := row["service"].(string)
			cur, _ := row["current_image"].(string)
			tgt, _ := row["target_image"].(string)
			diagServices = append(diagServices, map[string]any{
				"service":      svc,
				"status":       "updated",
				"from_version": cur,
				"to_version":   tgt,
			})
			if firstFrom == "" && cur != "" {
				firstFrom = cur
			}
			if firstTo == "" && tgt != "" {
				firstTo = tgt
			}
		}
	}
	sub := sqlite.Submission{
		Diagnostics: map[string]any{
			"services":          diagServices,
			"readiness_context": res.ReadinessContext,
		},
	}
	if firstFrom != "" {
		sub.FromVersion = &firstFrom
	}
	if firstTo != "" {
		sub.ToVersion = &firstTo
	}
	return sub
}

func (h *workerHost) handleRecoverTask(ctx context.Context, c task.Claim) error {
	_, envType, mode, action, err := h.queue.TaskExecutorInfo(ctx, c.ID)
	if err != nil {
		return h.queue.FailClaimedTask(ctx, c, "recover_target_missing")
	}
	if action == "readiness_recheck" {
		return h.queue.BeginReadinessRecheck(ctx, c)
	}
	switch envType {
	case "kubernetes":
		if mode == "helm_release" {
			return h.queue.ExecuteClaimedKubeRecovery(ctx, c, helmrelease.PrepareRecovery)
		}
		return h.queue.ExecuteClaimedKubeRecovery(ctx, c, runtimeprobe.PrepareKubeRecovery(source.ManifestMembership(h.queue.DiscoverySource, &h.queue.Outbound)))
	case "docker":
		return h.queue.ExecuteClaimedKubeRecovery(ctx, c, runtimeprobe.PrepareDockerRecovery)
	case "podman":
		return h.queue.ExecuteClaimedPodmanRecovery(ctx, c, runtimeprobe.PreparePodmanRecovery)
	case "portainer":
		return h.queue.ExecuteClaimedKubeRecovery(ctx, c, runtimeprobe.PrepareStackRecovery)
	case "ssh":
		if action == "rollback" {
			return h.queue.ExecuteClaimedKubeRecovery(ctx, c, sshruntime.PrepareHistoryRecovery)
		}
		return h.queue.ExecuteClaimedSSHRecovery(ctx, c, sshruntime.ApplyOwnedRecovery)
	default:
		return h.queue.FailClaimedTask(ctx, c, "unsupported_recover_runtime")
	}
}

func (h *workerHost) Pause() {
	h.paused.Store(true)
	h.mu.Lock()
	tc := h.taskCancel
	h.mu.Unlock()
	if tc != nil {
		tc()
	}
}
func (h *workerHost) Resume() { h.paused.Store(false) }
func (h *workerHost) IsStarted() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.started
}

func (h *workerHost) HasActiveWork(ctx context.Context, allowFetch bool) bool {
	if h.inFlight.Load() > 0 {
		return true
	}
	active, err := h.queue.HasActiveTasks(ctx, allowFetch)
	return err == nil && active
}

// Drain stops all background worker goroutines and waits until in-flight work finishes or ctx expires.
func (h *workerHost) Drain(ctx context.Context) error {
	h.Pause()
	h.mu.Lock()
	cancel := h.cancel
	h.cancel = nil
	h.started = false
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
