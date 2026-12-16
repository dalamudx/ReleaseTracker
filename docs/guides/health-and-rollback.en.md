---
title: Health checks and rollback
---

# Health checks and rollback

A successful update command does not mean the application is available. Health checks validate the result; rollback is a separate operator-confirmed action. Neither update nor probe failures roll back automatically.

## Choose a health check {#health-checks}

After deployment, readiness observation runs durably in the background and resumes after restarts.

| Strategy | Use when |
| --- | --- |
| Auto | Prefer runtime capabilities; a good first choice |
| Runtime native | The container has a healthcheck, or a Kubernetes workload's rollout status; without a healthcheck "running" is not application readiness |
| Helm status | Check the target revision, chart version and `deployed` status. Verify application endpoints separately |
| Manual HTTP | A public health endpoint whose status code or body must be checked |
| Manual TCP | Only port connectivity matters; the application protocol is not checked |
| Disabled | You verify the service externally |

HTTP probes require public addresses by default. Allowed ports are `80/8080` for HTTP and `443/8443/9443` for HTTPS. Only HTTPS hostnames with certificate verification enabled can use [trusted fake-IP ranges](../guides/notifications.md#security). Specify expected status codes such as `200,204`. If omitted, 200–399 is accepted, but redirects are still rejected.

Defaults: 600 s total deadline, 10 s per probe, 5 s interval, 10 s stability period, overridable per executor. Kubernetes observation follows the Pods of this rollout: a replaced Pod or a growing restart count resets the stability timer, and unreadable Pods never count as success. With digest references the actual image digest of every replica is verified; tag references cannot prove content is unchanged after a re-push.

## Failure policy {#failure-policy}

Readiness observation follows the executor's "On failure" setting:

- **Mark failed**: the task fails.
- **Mark degraded**: the update stays applied, the task ends as "Deployment marked degraded", and the run record starts with `degraded:`.

Neither reverts a completed update; a changed or unobservable target goes to manual handling. Probe failures record only a categorized reason (timeout, connection refused, unexpected status, ...), never URLs or response bodies.

Once the service recovers, expand the original deployment in the task queue and select **Recheck readiness**. This only reads the live state; it never redeploys. If the same deployment is stably ready, the original task and executor are updated while the initial failure and recheck history are retained.

You can also recheck from the current **Needs attention** check. It verifies the original deployment and reuses any queued or running check for that run. Repeated failures keep one active block without deleting previous results. A successful check clears only that deployment’s readiness blocks. Queued deployments may then start.

For older Helm tasks without a revision UID, ReleaseTracker checks the chart version, digest and revision against the original task, run history and current binding. It then verifies release status, workload ownership, UIDs, images and Pod readiness. A rolling restart alone does not invalidate the check. If evidence is incomplete or the target changed, follow the task's instructions for manual review. Rechecking does not create proof of archive installation.

## Kubernetes image pull grace {#image-pull}

When new Deployment Pods hit recoverable pull errors (timeouts, transient disconnects, registry 5xx), readiness expiry enters a read-only grace period: rechecks run every 30–120 seconds without redeploying or consuming attempts (restarts keep the original deadline). Missing images, auth errors, CrashLoopBackOff, and OOM do not qualify.

- **Setting**: Configure **Image pull grace period** in [global settings](../reference/settings.md#global) (default 1800s, range 0–3600, 0 disables); applies only to new readiness checks.
- **Scope**: Applies only to Deployments (not StatefulSets, DaemonSets, Helm, or other runtimes). Failed runs never auto-replay; use read-only recheck on the task page. With `Recreate`, grace does not prevent downtime — keep cluster alerts in place.

## Post-deploy read-only health watch {#runtime-watch}

Set **Post-deploy readiness watch** in [global settings](../reference/settings.md#global) (300–86400s, default `0` disabled) to periodically check the latest verified deployments (including configured HTTP/TCP probes). Three consecutive unhealthy checks, target drift, read failures, or repeated Pod restarts send a deduplicated alert to channels subscribed to task exceptions.

Checks up to 16 due targets per cycle, skipping active, pending-readiness, or needs-attention targets. Applies immediately and never deploys, rolls back, or alters history.

## Snapshots and retention {#snapshots}

Create a snapshot with an optional note in the executor’s snapshot history. Updates and rollbacks save a snapshot before writing; a failed capture stops the write. After a rollback, preview the pre-rollback snapshot to return to the state you just left.

[Snapshots](../reference/support.md#runtimes) exclude volumes, databases and migrations, and do not guarantee the same container or Pod IDs. Locked snapshots and those referenced by queued, running or needs-attention recovery tasks are protected, so the count may exceed the [system limit](../reference/settings.md#global). `verified` confirms integrity, not live recoverability.

| Integrity status | Meaning |
| --- | --- |
| `verified` | Matches stored SHA-256 and size |
| `legacy_unverified` | Missing integrity metadata; cannot restore directly |
| `invalid` | Verification failed; unusable |

Max snapshot size is 2 MiB. SHA-256 checks consistency only and is not a tamper-proof signature.

## Preview a rollback {#preview}

In the executor’s snapshot history, select a snapshot and click **Rollback** to review the integrity check and configuration changes. The preview does not modify the service or guarantee that the image is still available. Preview again if the live configuration changes.

## Recover a target {#rollback}

1. Pause automatic policies that could start new updates and check live state.
2. Confirm the application supports downgrade and back up affected data.
3. Review the preview scope and diff, then enter the executor name to confirm.
4. Check task results and verify application health independently.

- **Docker / Podman**: Checks engine and container identities. Group recovery also checks services, replica replacement records and image identities. Missing historical images block recovery.
  - Podman containers and Compose members can use multiple bridge networks. Recreation preserves aliases and interface names, keeps dynamic allocation, and restores explicitly assigned IP and MAC addresses. If the assignment method is unknown (for example, for API-created containers), the preview warns that recorded IP and MAC addresses will be pinned. A changed network identity, changed published ports, or an address in use by another container blocks cutover.
- **Portainer**: Replica recovery uses the API for the bound service only. Whole-stack recovery requires all live and saved services to be bound.
- **Kubernetes**: Restores bound container images by default. Restoring the full `spec` also replaces settings such as replica count and other containers. Preview again after switching scope. Unverifiable workload UIDs or image digests block recovery.
- **Helm**: Checks the retained revision’s UID, chart, user values and manifest before Helm creates a new rollback revision. Snapshot details never expose values or manifests.
- **Remote Compose (SSH)**: History recovery recreates only selected bound services. The previous image must still be verifiable locally. For locked projects, use the [project recovery flow](executors.md#ssh-compose); restoring files does not recreate containers.

For the instance database, see [Backup recovery](../operations/backup-and-upgrade.md#restore).
