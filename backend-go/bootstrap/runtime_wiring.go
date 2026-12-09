package bootstrap

import (
	"context"
	"errors"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/helmrelease"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/sshruntime"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	pool "github.com/dalamudx/ReleaseTracker/backend-go/usecase/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	hookuc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/webhook"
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
		rtType, mode, err := q.ExecutorRuntimeAndMode(ctx, executorID)
		if err != nil {
			return deployplan.Evidence{}, err
		}
		switch rtType {
		case "kubernetes":
			if mode == "helm_release" {
				return q.ReviewHelmDeploymentTask(ctx, executorID, taskID, helmrelease.ReadAdmission)
			}
			return q.ReviewKubeDeploymentTask(ctx, executorID, taskID, runtimeprobe.ReadKubeAdmission(source.ManifestMembership(q.DiscoverySource, nil)))
		case "portainer":
			return q.ReviewStackDeploymentTask(ctx, executorID, taskID, runtimeprobe.StackAdmissionReader(rc.portainers, executorID))
		case "docker", "podman":
			if mode == "docker_compose" || mode == "podman_compose" {
				return q.ReviewComposeTask(ctx, executorID, taskID, rtType, runtimeprobe.ContainerAdmissionReader(rc.engines, executorID))
			}
			return q.ReviewContainerDeploymentTask(ctx, executorID, taskID, rtType, runtimeprobe.ContainerAdmissionReader(rc.engines, executorID))
		case "ssh":
			return q.ReviewSSHDeploymentTask(ctx, executorID, taskID, sshruntime.ReadOwnedAdmission)
		default:
			return deployplan.Evidence{}, errors.New("unsupported executor runtime type")
		}
	}
}

func multiRuntimeRecoveryRead(ctx context.Context, m runtimeconn.Material, ref, snap recovery.Object) (recovery.Comparison, error) {
	if m.Kind == "kubernetes" && ref["mode"] == "helm_release" {
		return helmrelease.ReadRecovery(ctx, m, ref, snap)
	}
	if m.Kind == "ssh" {
		return recovery.Comparison{}, recovery.ErrReview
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
	controller.RegisterSSHDiscovery(r, q, sshruntime.DiscoverProjects)
	controller.RegisterDeploymentPlans(r, q, planRead)
	controller.RegisterDeploymentApproval(r, q, planRead)
	controller.RegisterManagementCRUD(r, q, access, sshruntime.DiscoverHostKey, sshruntime.TestConnection)
	controller.RegisterExecutorCRUD(r, q, access, runtimeprobe.ConfigurationImages, sshruntime.AnalyzeComposeProject)
}
