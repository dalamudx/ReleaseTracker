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

## Kubernetes image pull grace {#image-pull}

When new Deployment Pods encounter recoverable image pull errors such as timeouts, transient disconnects or registry 5xx responses, a read-only grace period starts at the readiness deadline. Rechecks run every 30–120 seconds without redeploying or consuming attempts. Restarts preserve the deadline. Readiness during grace completes the original task and records the delay. Timeouts follow the [failure policy](#failure-policy). Missing images, authentication failures, CrashLoopBackOff and OOM do not qualify.

- Tune the grace period with "Image pull grace period" in [global settings](../reference/settings.md#global): default 1800, range 0–3600, 0 disables. A save applies to new readiness observations, while tasks already recorded keep the deadline saved with them.
- Deployments only; not StatefulSets, DaemonSets, Helm or other runtimes.
- Failed tasks are not replayed automatically; trigger a read-only readiness recheck from the task page.
- With the `Recreate` strategy an unavailable image causes an outage; the grace period is not an availability guarantee, so keep cluster alerting.

## Read-only post-deployment monitoring {#runtime-watch}

With "Deployment health inspections" set in [global settings](../reference/settings.md#global) (300–86400 s; default `0` disables), targets whose latest successful deployment passed readiness verification are checked periodically and read-only, including configured HTTP/TCP probes. A save starts or stops the watch at the new interval and a restart keeps the saved value. Three consecutive unhealthy results, drift, unreadable targets or repeated Pod restarts send one deduplicated alert to notifiers subscribed to "Task processing error".

Each pass checks up to 16 due targets, skipping those being updated, awaiting readiness or needing attention. The configured interval is a minimum. Monitoring never deploys, rolls back or rewrites history. Keep cluster and application monitoring in place.

## Snapshots and retention {#snapshots}

[Snapshot and recovery coverage](../reference/support.md#runtimes) varies by target. Snapshots exclude persistent volumes, application databases and migration results. Container and Pod IDs may change.

Review time and image in the executor's snapshot history. Locked snapshots are excluded from pruning and cannot be deleted directly; snapshots in use by a rollback are protected. Retention is set in [System settings](../reference/settings.md#global); protected snapshots can make the actual count exceed it.

The snapshot API reports integrity status:

| Status | Meaning |
| --- | --- |
| `verified` | Content matches the stored SHA-256 and size |
| `legacy_unverified` | Integrity metadata is missing. The snapshot cannot be restored directly |
| `invalid` | Verification failed; cannot be used for recovery |

A snapshot is limited to 2 MiB. SHA-256 is a consistency check, not a signature, and cannot defend against a database writer changing both content and digest.

## Preview a rollback {#preview}

Select **Rollback** in the executor's snapshot history. The dialog automatically checks the snapshot and shows the configuration diff. To preview through the API, use an administrator token and include any deployment subpath in `RT_BASE`.

```bash
curl --fail-with-body -X POST \
  "$RT_BASE/api/executors/$EXECUTOR_ID/rollback/preview" \
  -H "Authorization: Bearer $RT_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"snapshot_id": 42, "include_diff": true}'
```

Omitting `snapshot_id` selects the latest snapshot for preview only. Check that `snapshot_valid` is `true`, `integrity_status` is `verified`, and `configuration_diff` is untruncated and contains `review_fingerprint`. For failures, read `validation_error`. Preview creates no task, changes no runtime state and cannot guarantee image availability.

For `POST /api/executors/{id}/rollback`, submit the explicit `snapshot_id` and the `review_fingerprint` from that snapshot's latest preview. Checks run at submission and execution. If the live state changes, preview and review the diff again.

## Recover a target {#rollback}

1. Pause automatic policies that may trigger new updates and check the actual runtime state.
2. Confirm the application supports downgrade and back up affected application data.
3. Review the recovery scope and diff, then enter the executor name to confirm rollback.
4. Check the task queue and run history for the result. Verify application health independently.

Portainer replica snapshots restore only the bound service. Whole-stack recovery requires both the live and saved service sets to match the bindings. Kubernetes workload snapshots may restore the full `spec`. Verify the workload UID is unchanged and image digests can be confirmed. If no usable snapshot exists, check the cluster's revision history. For Helm releases, check the revision with `helm history` before running `helm rollback`.

Remote Compose targets managed over SSH use the project recovery flow; see [Remote Compose targets (via SSH)](executors.md#ssh-compose). Restoring the instance database is different from executor rollback; see [Backup recovery](../operations/backup-and-upgrade.md#restore).
