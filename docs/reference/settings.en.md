---
title: System settings
---

# System settings

Database backups include the configuration under **System Settings**. See [Trackers](../guides/trackers.md) for source filters and [Executors](../guides/executors.md) for update policies.

## Global configuration {#global}

| Setting | Default / range | Effect |
| --- | --- | --- |
| Public Base URL | Empty by default. Use a canonical absolute HTTPS URL | Used for notification links, the frontend base path, OIDC callbacks and repository webhooks. Include the deployment subpath |
| Time zone | `UTC`; valid IANA zone such as `Asia/Shanghai` | Date display, maintenance windows and times in notification messages |
| Log level | `INFO` (`DEBUG/INFO/WARNING/ERROR`) | Read at service startup |
| Fetch retry count | 3 (0–10) | Set when the task enters the queue. Use 0 to stop after the first failure |
| Trusted IP ranges | Empty, IPv4 / IPv6 CIDRs | Allow additional addresses for outbound HTTPS hostnames, e.g. `198.18.0.0/15`. Changes apply on the next request. Clear to restore default checks |
| Source redirects | Disabled | Git, OCI registries and Helm share this setting. Allow up to five same-origin HTTPS redirects. Anonymous public GitHub release downloads may also redirect from `github.com` to `release-assets.githubusercontent.com`. Credentials never cross origins, and Chart digest checks still apply. Upgrades retain the previous OCI setting. |
| Readiness defaults | See [Health checks](../guides/health-and-rollback.md#health-checks) | Used when an executor does not override them |
| Release channel history | 20 (1–1000) | Counted separately for each channel of each source. Current targets and pending deployments or restores keep their records beyond the limit |
| Executor runtime snapshots | 10; 1–1000 | Snapshots kept per executor; locked or claimed snapshots are protected, so the actual count may be higher |
| Backup retention | 7; 1–100 | Full backups kept in the data directory's `backups` folder |
| Automatic backup interval | 0 (off); 0–8760 hours | Interval for automatic full backups, see [Online backup](../operations/backup-and-upgrade.md#online-backup) |
| Deployment and recovery concurrency | 1 (1–3) | Both operations share slots. Running operations finish after a reduction |
| Worker polling interval | 2 seconds (1–60) | Time between checks for new work |
| Image pull grace | 1800 seconds (0–3600) | Applies to new Kubernetes readiness observations |
| Runtime health inspection interval | 0 (off) or 300–86400 seconds | Read-only checks after deployment |
| Online restore | Enabled on POSIX | Administrators only. Restart the service after changing this setting |
| Pre-migration backup | Enabled | Backs up the database and system secrets before pending migrations. Disable only if another backup covers both |
| Allowed CORS origins | Empty | Specify HTTP(S) origins with scheme and any non-default port. Omit paths and wildcards |
| Trusted reverse proxies | `127.0.0.1` | Enter proxy IPs or CIDRs. Use `*` alone only if every direct peer is a trusted proxy |
| Metrics scrape token | Unconfigured | Generate, rotate or revoke the token for [Prometheus monitoring](../operations/backup-and-upgrade.md#metrics) |

The scheduler prunes history and snapshots on its first run and hourly thereafter. Fetches also prune the affected tracker’s history. Back up before lowering limits. Save the settings before using **Clean now**.

**Before upgrading:** Git, OCI, Helm and OIDC requests share address checks with notifications and HTTP health checks. If a repository or identity provider resolves to non-public addresses, add only the necessary CIDRs first and verify local administrator access. Source previews, changelogs, image verification and chart downloads use the same rules.

Every request and redirect checks all DNS answers. Exceptions require an HTTPS hostname and certificate verification. They do not apply to plain HTTP, IP literals or requests with certificate checks disabled. Protected destinations such as loopback, link-local and cloud metadata addresses remain blocked. Deployment environment connections retain their own network and authentication settings.

To pin connections to validated IPs, these requests connect directly and do not use `HTTP_PROXY` or `HTTPS_PROXY`. For transparent proxies, configure the actual address pool returned by DNS.

See [Reverse proxy and sub-paths](../operations/reverse-proxy.md) for inbound requests and [Backup, upgrade and keys](../operations/backup-and-upgrade.md#keys) for key rotation.

## Runtime timeouts and retries {#operation-policy}

For Portainer and SSH, the default timeout is 20 seconds per read and 90 seconds per write. Portainer retries a transient read failure once by default, but never automatically retries a timed-out write. [Check the live state](troubleshooting.md#update-timeout) before retrying.
