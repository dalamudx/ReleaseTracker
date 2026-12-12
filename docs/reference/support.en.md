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
| Kubernetes workload | Update container images and pull policies as needed | No automatic snapshot | Yes, with pull grace for Deployments | Use an existing valid snapshot or cluster revision history |
| Helm release | `helm upgrade --reuse-values` | Relies on Helm revision history | Helm status | Restore a specific revision with `helm rollback` |
| Remote Compose (via SSH) | Rewrite Compose / env / override file and run Compose over SSH | Project files | Yes | Restore configuration files; containers are not rolled back |

Additional limits:

- Portainer excludes Swarm, Kubernetes and Git-backed stacks. Stack file writes require all services. See [Create and bind](../guides/executors.md#bindings) for single-service replacement limits.
- Kubernetes supports Deployments, StatefulSets and DaemonSets only. Jobs and CronJobs are excluded. Configure the `Never` pull policy override [per workload executor](../guides/executors.md#images).
- Helm 3 discovers existing releases through Helm markers on workloads. Revision checks require the Secrets storage driver. The standard snapshot preview does not support Helm releases.
- Remote Compose over SSH needs a Docker or Podman Compose tool on the remote host and refuses complex image expressions or shared variables.
- No target rolls back automatically after a failed update or health check; recovery does not restore persistent volumes or application data.

See [Health checks and rollback](../guides/health-and-rollback.md) for operating requirements.

## Sources and notifications {#sources}

| Area | Support / limits |
| --- | --- |
| Version sources | GitHub, GitLab, Gitea, Helm charts and OCI registries. Only chart and container image sources can be bound to executors |
| Repository webhooks | Release and successful Actions events from GitHub, GitLab, Gitea and Forgejo; they only trigger refreshes |
| Release channels | `stable`, `prerelease`, `beta`, `canary` |
| Version filters | Include / exclude regexes match tags, not release bodies or authors |
| Publish times | Depend on upstream metadata; first-observed time is not the real publish time |
| Notifications | Generic Webhook, WeCom, Feishu, DingTalk, Discord, Slack, Telegram; no custom headers, Feishu/DingTalk signing, or manual replay after final failure |

Public-address limits for notifications and HTTP probes are described in [Notification security](../guides/notifications.md#security).

## Data and API {#data}

After a migration, older application versions are not guaranteed to read the new schema; downgrade using the [backup recovery process](../operations/backup-and-upgrade.md#restore). Execution history is for diagnostics, not a complete audit log. API compatibility across versions is not guaranteed. The instance does not serve interactive API documentation at `/docs`.
