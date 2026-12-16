---
title: Support scope
---

# Support scope

For configuration, see [Executors and update policies](../guides/executors.md).

## Deployment and accounts {#deployment}

| Area | Boundary |
| --- | --- |
| Deployment | Single instance, single scheduler; SQLite WAL is not a multi-replica coordination mechanism |
| Official image | `linux/amd64`; the container runs as root by default |
| Administration | One administrator; no registration, RBAC or tenant isolation |
| OIDC | One provider bound to the one administrator identity |
| Cross-origin | Same-origin by default. Add explicit CORS origins in global settings to enable cross-origin access. Authentication and HTTPS still apply |

## Runtime targets {#runtimes}

| Target | Update method | Pre-update snapshot | Readiness observation | Recovery |
| --- | --- | --- | --- | --- |
| Docker / Podman container | Recreate from inspected configuration | Yes | Yes | Manual snapshot rollback |
| Docker / Podman Compose group | Recreate selected services | Group configuration | Yes | Manual restore after project and member identity checks |
| Portainer standalone stack | Update bound services through the Portainer API | Replicas or entire stack | Yes | Restore within the snapshot and binding scope |
| Kubernetes workload | Update container images and pull policies as needed | Workload configuration and image digests | Yes, with pull grace for Deployments | Bound container images by default; optionally the full `spec` |
| Helm release | `helm upgrade --reuse-values` | Revision identity, chart version, user values and manifest | Helm status | Verify the historical revision and run `helm rollback` |
| Remote Compose (via SSH) | Rewrite Compose / env / override files and run Compose over SSH | Project files and service image identities | Yes | Restore bound services from history; handle locked files or verify and unlock separately |

Additional limits:

- Portainer excludes Swarm, Kubernetes and Git-backed stacks. Stack file writes require all services. See [Create and bind](../guides/executors.md#bindings) for single-service replacement limits.
- Kubernetes supports Deployments, StatefulSets and DaemonSets only. Jobs and CronJobs are excluded. Configure the `Never` pull policy override [per workload executor](../guides/executors.md#images).
- Helm 3 discovers existing releases through Helm markers on workloads. Revision checks require the Secrets storage driver. A snapshot cannot recreate a revision pruned by Helm.
- Remote Compose over SSH needs a Docker or Podman Compose tool on the remote host and refuses complex image expressions or shared variables.
- No target rolls back automatically after a failed update or health check; recovery does not restore persistent volumes or application data.

See [Health checks and rollback](../guides/health-and-rollback.md) for operating requirements.

## Sources and notifications {#sources}

| Area | Support / limits |
| --- | --- |
| Version sources | GitHub, GitLab, Gitea, Forgejo, Gitee, GitCode, CNB, Helm charts and OCI registries. Only chart and container image sources can be bound to executors |
| Repository webhooks | Release and successful Actions events from GitHub, GitLab, Gitea and Forgejo; they only trigger refreshes |
| Release channels | `stable`, `prerelease`, `beta`, `canary` |
| Version filters | Include / exclude regexes match tags, not release bodies or authors |
| Publish times | Depend on upstream metadata; first-observed time is not the real publish time |
| Notifications | Generic Webhook, WeCom, Feishu, DingTalk, Discord, Slack, Telegram; no custom headers, Feishu/DingTalk signing, or manual replay after final failure |

Public-address limits for notifications and HTTP probes are described in [Notification security](../guides/notifications.md#security).

## Data and diagnostics {#data}

- **Schema compatibility**: Older app versions are not guaranteed to read a migrated schema; downgrade via [backup recovery](../operations/backup-and-upgrade.md#restore).
- **Execution history**: Use it for diagnostics, not as a complete audit log.
