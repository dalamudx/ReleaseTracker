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
| Trusted IP ranges | Empty, IPv4 or IPv6 CIDRs | For outbound HTTPS notifications and HTTP health checks only. Enter the proxy’s fake-IP pool, e.g. `198.18.0.0/15`. Hostname verification still applies. Protected addresses are excluded. Clear and save to restore default checks |
| OCI registry redirects | Disabled | Enable only if the registry requires redirects. Security checks still apply |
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
| Metrics scrape token | Unconfigured | Set, rotate or revoke the dedicated `/metrics` Bearer token. An unconfigured endpoint returns 404. A missing or invalid credential returns 401 once configured |

The scheduler prunes history and snapshots on its first run and hourly thereafter. Fetches also prune the affected tracker’s history. Back up before lowering limits. Save the settings before using **Clean now**.

Release fetching, registries and runtime connections need no fake-IP exception. See [Reverse proxy and sub-paths](../operations/reverse-proxy.md) for inbound requests and [Backup, upgrade and keys](../operations/backup-and-upgrade.md#keys) for key rotation.

## Runtime operation policy (API) {#operation-policy}

Set `config.operation_policy` through the runtime connection API. There is no dedicated form. Keep the other `config` keys when applying this fragment.

```json
{
  "operation_policy": {
    "read_timeout_seconds": 20,
    "write_timeout_seconds": 90,
    "read_retries": 1
  }
}
```

| Field | Default | Valid range (integer) |
| --- | --- | --- |
| `read_timeout_seconds` | 20 s | 1–600 |
| `write_timeout_seconds` | 90 s | 1–600 |
| `read_retries` | 1 additional attempt | 0–3; 0 disables retries |

Portainer uses `read_retries` for transient read failures and never automatically replays timed-out writes. SSH uses the read timeout for connections and reads, and the write timeout for remote writes including Compose updates. Direct Docker, Podman, Kubernetes and Helm operations ignore these settings.

Timeouts apply per operation. After a timed-out write, [check the actual state](troubleshooting.md#update-timeout) before retrying.
