package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/task"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/helmrelease"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/sshruntime"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/worker"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/notifications"
)

// workerHost manages the lifecycle of all 9 background daemon loops under scheduler_host control:
// task_queue, scheduler, executor_scheduler, readiness, runtime_health_watch,
// repository_webhook_scheduler, notification_outbox, release_notification_outbox, admission_notification_outbox.
type workerHost struct {
	queue     *sqlite.Queue
	backup    *sqlite.InstanceBackup
	clients   *runtimeClients
	deliverer notifications.Deliverer
	logger    *slog.Logger
	now       func() time.Time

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
		now:       nowFn,
	}
}

// Start launches all 9 background daemon loops owned by scheduler_host.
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

	// 2. scheduler daemon (scheduled tracker checks, periodic backups, retention/history cleanup)
	h.spawn(ctx, "scheduler", func(c context.Context) {
		h.runTickerLoop(c, 30*time.Second, func(tc context.Context) {
			now := h.now()
			_, _ = h.queue.EnqueueScheduledTrackers(tc, now)
			h.runScheduledBackupIfDue(tc, now)
			_, _ = h.queue.CleanupReleaseHistory(tc, nil, false)
			_, _ = h.queue.CleanupSnapshotHistory(tc)
			_, _ = h.queue.PruneFetchRuns(tc, 30, 500, now)
			_, _ = h.queue.PruneOldExecutorRuns(tc, 90, now)
		})
	})

	// 3. executor_scheduler daemon (auto-update desired state dispatch)
	h.spawn(ctx, "executor_scheduler", func(c context.Context) {
		h.runTickerLoop(c, 5*time.Second, func(tc context.Context) {
			_, _ = h.queue.DispatchDesired(tc, h.now())
		})
	})

	// 4. readiness daemon (convergence observation and finalization)
	h.spawn(ctx, "readiness", func(c context.Context) {
		h.runTickerLoop(c, 2*time.Second, func(tc context.Context) {
			for i := 0; i < 8 && tc.Err() == nil; i++ {
				worked, err := h.queue.ObserveReadiness(tc, probe)
				if err != nil || !worked {
					break
				}
			}
			for i := 0; i < 8 && tc.Err() == nil; i++ {
				worked, err := h.queue.FinalizeReadiness(tc)
				if err != nil || !worked {
					break
				}
			}
		})
	})

	// 5. runtime_health_watch daemon (post-deployment runtime health watch)
	h.spawn(ctx, "runtime_health_watch", func(c context.Context) {
		h.runTickerLoop(c, 10*time.Second, func(tc context.Context) {
			_, _ = h.queue.InspectRuntimeHealth(tc, probe)
		})
	})

	// 6. repository_webhook_scheduler daemon (inbound webhook receipt fetch dispatch)
	h.spawn(ctx, "repository_webhook_scheduler", func(c context.Context) {
		h.runTickerLoop(c, 2*time.Second, func(tc context.Context) {
			_, _ = h.queue.DispatchWebhookFetch(tc, h.now())
		})
	})

	// 7. notification_outbox daemon (executor intent expansion + delivery)
	h.spawn(ctx, "notification_outbox", func(c context.Context) {
		_ = h.queue.RecoverExecutorSending(c, float64(h.now().UnixNano())/1e9, notifications.MaxAttempts)
		h.runTickerLoop(c, 2*time.Second, func(tc context.Context) {
			for i := 0; i < 8 && tc.Err() == nil; i++ {
				worked, err := outbox.ExpandOneExecutorIntent(tc)
				if err != nil || !worked {
					break
				}
			}
			for i := 0; i < 8 && tc.Err() == nil; i++ {
				worked, err := outbox.DeliverOneExecutor(tc)
				if err != nil || !worked {
					break
				}
			}
		})
	})

	// 8. release_notification_outbox daemon (release/system alert delivery)
	h.spawn(ctx, "release_notification_outbox", func(c context.Context) {
		h.runTickerLoop(c, 2*time.Second, func(tc context.Context) {
			for i := 0; i < 8 && tc.Err() == nil; i++ {
				worked, err := outbox.DeliverOneRelease(tc)
				if err != nil || !worked {
					break
				}
			}
		})
	})

	// 9. admission_notification_outbox daemon (approval/admission event expansion + delivery)
	h.spawn(ctx, "admission_notification_outbox", func(c context.Context) {
		h.runTickerLoop(c, 2*time.Second, func(tc context.Context) {
			for i := 0; i < 8 && tc.Err() == nil; i++ {
				worked, err := outbox.ExpandOneAdmissionEvent(tc)
				if err != nil || !worked {
					break
				}
			}
			for i := 0; i < 8 && tc.Err() == nil; i++ {
				worked, err := outbox.DeliverOneAdmission(tc)
				if err != nil || !worked {
					break
				}
			}
		})
	})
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
	if err != nil || intervalHours <= 0 {
		return
	}
	latest, ok := h.backup.LatestArchiveTime()
	if ok && float64(now.Unix())-latest < float64(intervalHours)*3600 {
		return
	}
	_, _ = h.backup.Create(ctx, nil, true)
}

func (h *workerHost) runTaskQueueLoop(ctx context.Context) {
	handlers := map[string]worker.Handler{
		"fetch":   h.wrapTask(worker.FetchHandler(h.queue, fetch.Execute(h.queue, source.ReleaseReader(nil)))),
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
			h.logger.Warn("worker.task_queue.restarting", "error", err)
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
	execID, rtType, mode, _, err := h.queue.TaskExecutorInfo(ctx, c.ID)
	if err != nil || execID <= 0 {
		return h.queue.FailClaimedTask(ctx, c, "executor_missing")
	}
	planRead := planEvidenceReader(h.queue, h.clients)
	ev, err := planRead(ctx, execID, c.ID)
	if err != nil {
		return h.queue.FailClaimedTask(ctx, c, "admission_failed")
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
		h.logger.Warn("worker.deploy.approval_verify_failed", "task_id", c.ID, "error", err)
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
	switch rtType {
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
			w, sub, err = h.queue.SubmitKubeDeployment(ctx, c, runID, source.ManifestMembership(h.queue.DiscoverySource, nil))
		}
	default:
		return h.queue.FinishDeploymentRun(ctx, c, runID, "failed", "unsupported_runtime", "Unsupported runtime type")
	}
	if err != nil {
		if w.MutationStarted() {
			_ = h.queue.FinishDeploymentRun(ctx, c, runID, "needs_attention", "", "Deployment mutation started before error; verification required")
			return nil
		}
		return h.queue.FinishDeploymentRun(ctx, c, runID, "failed", "deploy_failed", "")
	}
	if rtType == "ssh" {
		if sshRes.Skipped {
			return h.queue.FinishDeploymentRun(ctx, c, runID, "no_change", "", "SSH compose target already matches desired image")
		}
		sub = sshSubmissionFromResult(sshRes)
	}
	if err := h.queue.HandoffReadiness(ctx, w, sub); err != nil {
		_ = h.queue.FinishDeploymentRun(ctx, c, runID, "needs_attention", "", "Readiness handoff failed after submission")
	}
	return nil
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
	_, rtType, mode, action, err := h.queue.TaskExecutorInfo(ctx, c.ID)
	if err != nil {
		return h.queue.FailClaimedTask(ctx, c, "recover_target_missing")
	}
	if action == "readiness_recheck" {
		return h.queue.BeginReadinessRecheck(ctx, c)
	}
	switch rtType {
	case "kubernetes":
		if mode == "helm_release" {
			return h.queue.ExecuteClaimedKubeRecovery(ctx, c, helmrelease.PrepareRecovery)
		}
		return h.queue.ExecuteClaimedKubeRecovery(ctx, c, runtimeprobe.PrepareKubeRecovery(source.ManifestMembership(h.queue.DiscoverySource, nil)))
	case "docker":
		return h.queue.ExecuteClaimedKubeRecovery(ctx, c, runtimeprobe.PrepareDockerRecovery)
	case "podman":
		return h.queue.ExecuteClaimedPodmanRecovery(ctx, c, runtimeprobe.PreparePodmanRecovery)
	case "portainer":
		return h.queue.ExecuteClaimedKubeRecovery(ctx, c, runtimeprobe.PrepareStackRecovery)
	case "ssh":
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
