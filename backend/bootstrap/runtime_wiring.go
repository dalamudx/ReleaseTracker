package bootstrap

import (
	"context"
	"errors"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/helmrelease"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
	"github.com/dalamudx/ReleaseTracker/backend/repository/sqlite"
	pool "github.com/dalamudx/ReleaseTracker/backend/usecase/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
	hookuc "github.com/dalamudx/ReleaseTracker/backend/usecase/webhook"
	"github.com/gin-gonic/gin"
)

type runtimeClients struct {
	engines    *pool.Pool[*runtimeprobe.Engine]
	portainers *pool.Pool[*runtimeprobe.Portainer]
}

func newRuntimeClients(q *sqlite.Queue) *runtimeClients {
	return &runtimeClients{
		engines:    pool.New(q, runtimeprobe.NewEngine),
		portainers: pool.New(q, runtimeprobe.NewPortainer),
	}
}

func (rc *runtimeClients) Close() {
	if rc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if rc.engines != nil {
		_ = rc.engines.Shutdown(ctx)
	}
	if rc.portainers != nil {
		_ = rc.portainers.Shutdown(ctx)
	}
}

func planEvidenceReader(q *sqlite.Queue, rc *runtimeClients) taskmgmt.PlanEvidenceRead {
	return func(ctx context.Context, executorID, taskID int64) (deployplan.Evidence, error) {
		envType, mode, err := q.ExecutorEnvironmentTypeAndMode(ctx, executorID)
		if err != nil {
			return deployplan.Evidence{}, err
		}
		switch envType {
		case "kubernetes":
			if mode == "helm_release" {
				return q.ReviewHelmDeploymentTask(ctx, executorID, taskID, helmrelease.ReadAdmission)
			}
			return q.ReviewKubeDeploymentTask(ctx, executorID, taskID, runtimeprobe.ReadKubeAdmission(source.ManifestMembership(q.DiscoverySource, &q.Outbound)))
		case "portainer":
			return q.ReviewStackDeploymentTask(ctx, executorID, taskID, runtimeprobe.StackAdmissionReader(rc.portainers, executorID))
		case "docker", "podman":
			if mode == "docker_compose" || mode == "podman_compose" {
				return q.ReviewComposeTask(ctx, executorID, taskID, envType, runtimeprobe.ContainerAdmissionReader(rc.engines, executorID))
			}
			return q.ReviewContainerDeploymentTask(ctx, executorID, taskID, envType, runtimeprobe.ContainerAdmissionReader(rc.engines, executorID))
		case "ssh":
			return q.ReviewSSHDeploymentTask(ctx, executorID, taskID, sshruntime.ReadOwnedAdmission)
		default:
			return deployplan.Evidence{}, errors.New("unsupported executor deployment environment type")
		}
	}
}

func multiRuntimeRecoveryRead(ctx context.Context, m deployenv.Material, ref, snap recovery.Object) (recovery.Comparison, error) {
	if m.Kind == "kubernetes" && ref["mode"] == "helm_release" {
		return helmrelease.ReadRecovery(ctx, m, ref, snap)
	}
	if m.Kind == "ssh" {
		return sshruntime.ReadHistoryRecovery(ctx, m, ref, snap)
	}
	return runtimeprobe.ReadKubeRecovery(ctx, m, ref, snap)
}

// registerRuntimeAndApprovalRoutes mounts all live runtime discovery, target inspection,
// executor configuration, deployment plan/approval, Helm takeover, rollback, and inbound webhook routes.
func registerRuntimeAndApprovalRoutes(r gin.IRoutes, q *sqlite.Queue, rc *runtimeClients, access identity.Access) {
	planRead := planEvidenceReader(q, rc)
	r.POST("/api/webhooks/repository/:hook_id", controller.RepositoryWebhook(&hookuc.Receiver{Store: q}))
	controller.RegisterRuntimeDiscovery(r, q, runtimeprobe.Discover)
	controller.RegisterRuntimeTargets(r, q, adapter.DiscoverTargets)
	controller.RegisterExecutorConfiguration(r, q, runtimeprobe.ConfigurationImages)
	controller.RegisterHelmTakeover(r, q, helmrelease.ReadTakeover)
	controller.RegisterKubeRollback(r, q, multiRuntimeRecoveryRead)
	controller.RegisterSnapshotCapture(r, q)
	controller.RegisterSSHDiscovery(r, q, sshruntime.DiscoverProjects)
	controller.RegisterDeploymentPlans(r, q, planRead)
	controller.RegisterDeploymentApproval(r, q, planRead)
	controller.RegisterManagementCRUD(r, q, access, sshruntime.DiscoverHostKey, sshruntime.TestConnection)
	controller.RegisterExecutorCRUD(r, q, access, executorDraftPreview(q), sshruntime.AnalyzeComposeProject)
}
