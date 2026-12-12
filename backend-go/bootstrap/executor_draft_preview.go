package bootstrap

import (
	"context"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/helmrelease"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/sshruntime"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
)

func executorDraftPreview(q *sqlite.Queue) func(context.Context, *int64, executormgmt.ExecutorInput) (map[string]any, error) {
	kube := runtimeprobe.ReadKubeAdmission(source.ManifestMembership(q.DiscoverySource, nil))
	return func(ctx context.Context, id *int64, in executormgmt.ExecutorInput) (map[string]any, error) {
		return q.PreviewExecutorConfiguration(ctx, id, in, func(ctx context.Context, d sqlite.ExecutorDraft, key []byte) (deployplan.Evidence, error) {
			m, ref := d.Material, d.Ref
			switch m.Kind {
			case "kubernetes":
				switch ref["mode"] {
				case "helm_release":
					return helmrelease.ReadAdmission(ctx, m, ref, key, d.Chart, d.Installed)
				case "kubernetes_workload":
					return kube(ctx, m, ref, key, d.Bindings)
				}
			case "docker", "podman", "portainer":
				// A draft can change connections. Never replace an entry in the worker's executor pool.
				clients := newRuntimeClients(q)
				defer clients.Close()
				if m.Kind == "portainer" && ref["mode"] == "portainer_stack" {
					return runtimeprobe.StackAdmissionReader(clients.portainers, m.ID)(ctx, m, ref, key, d.Bindings)
				}
				if m.Kind != "portainer" && (ref["mode"] == "container" || ref["mode"] == "docker_compose") {
					return runtimeprobe.ContainerAdmissionReader(clients.engines, m.ID)(ctx, m, ref, key, d.Bindings)
				}
			case "ssh":
				if ref["mode"] == "ssh_compose" {
					owner, err := sshruntime.ReadProjectOwner(ctx, m, d.Jump, ref)
					if err != nil {
						return deployplan.Evidence{}, err
					}
					return sshruntime.ReadOwnedAdmission(ctx, m, d.Jump, ref, owner, key, d.Bindings)
				}
			}
			return deployplan.Evidence{}, deployplan.ErrEvidence
		})
	}
}
