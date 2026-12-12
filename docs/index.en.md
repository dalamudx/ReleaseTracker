---
title: ReleaseTracker Wiki
---

# ReleaseTracker

ReleaseTracker tracks Git releases, container images and Helm charts. For release alerts alone, set up a tracker and a notifier. No executor is required.

## Get started {#next-steps}

- **New instance:** [Install, sign in and check your first project](getting-started/installation.md).
- **Existing instance:** [Back up and upgrade](operations/backup-and-upgrade.md#upgrade) · [Switch from 1.1.19 to Go](operations/go-cutover-and-rollback.md).

## Concepts {#what-it-is}

| Object | Purpose |
| --- | --- |
| Tracker | Groups one or more version sources for a project |
| Version source | A Git repository, Helm chart, or OCI registry providing versions |
| Release channel | Filters source versions by release status and version rules |
| Runtime connection | Access to Docker, Podman, Portainer, Kubernetes or an SSH host |
| Executor | Binds a container image or Helm chart channel to a target and applies updates according to policy |
| Notifier | Sends release and execution events to Webhook, WeCom, Feishu, Telegram and other channels |

**Version history** records upstream releases. **Executor snapshots** restore target configuration. **Instance backups** restore ReleaseTracker’s database and keys. Back up application data separately.

## Find a task {#who-it-is-for}

| I want to… | Documentation |
| --- | --- |
| Filter versions, configure a changelog or repository webhooks | [Trackers and version rules](guides/trackers.md) |
| Connect private sources, container platforms or SSH hosts | [Credentials and runtimes](guides/runtime-connections.md) |
| Configure automatic updates, maintenance windows and approvals | [Executors and update policies](guides/executors.md) |
| Validate an update or roll back | [Health checks and rollback](guides/health-and-rollback.md) |
| Receive events or customize message templates | [Notifications](guides/notifications.md) |
| Set up HTTPS, sub-paths, or SSO | [Reverse proxy](operations/reverse-proxy.md) · [Administrator and OIDC](operations/accounts-and-oidc.md) |
| Back up, restore, upgrade, or rotate keys | [Backup, upgrade, and keys](operations/backup-and-upgrade.md) |
| Look up settings, support, or errors | [System settings](reference/settings.md) · [Support scope](reference/support.md) · [Troubleshooting](reference/troubleshooting.md) |

## Before running updates {#core-capabilities}

Run one instance. Check the selected version and bindings manually before enabling automatic updates. Failed updates do not roll back automatically. See the [support matrix](reference/support.md).
