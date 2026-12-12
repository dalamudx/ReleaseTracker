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

When new Deployment Pods hit recoverable pull errors (timeouts, transient disconnects, registry 5xx), readiness expiry enters a read-only grace period: rechecks run every 30–120 seconds without redeploying or consuming attempts (restarts keep the original deadline). Missing images, auth errors, CrashLoopBackOff, and OOM do not qualify.

- **Setting**: Configure **Image pull grace period** in [global settings](../reference/settings.md#global) (default 1800s, range 0–3600, 0 disables); applies only to new readiness checks.
- **Scope**: Applies only to Deployments (not StatefulSets, DaemonSets, Helm, or other runtimes). Failed runs never auto-replay; use read-only recheck on the task page. With `Recreate`, grace does not prevent downtime — keep cluster alerts in place.

## Post-deploy read-only health watch {#runtime-watch}

Set **Post-deploy readiness watch** in [global settings](../reference/settings.md#global) (300–86400s, default `0` disabled) to periodically check the latest verified deployments (including configured HTTP/TCP probes). Three consecutive unhealthy checks, target drift, read failures, or repeated Pod restarts send a deduplicated alert to channels subscribed to task exceptions.

Checks up to 16 due targets per cycle, skipping active, pending-readiness, or needs-attention targets. Applies immediately and never deploys, rolls back, or alters history.

## Snapshots and retention {#snapshots}

[Snapshot coverage](../reference/support.md#runtimes) varies by platform and excludes persistent volumes, databases, migrations, and container/Pod IDs. Locked or in-use snapshots are protected (actual count may exceed the [system limit](../reference/settings.md#global)).

| Integrity status | Meaning |
| --- | --- |
| `verified` | Matches stored SHA-256 and size |
| `legacy_unverified` | Missing integrity metadata; cannot restore directly |
| `invalid` | Verification failed; unusable |

Max snapshot size is 2 MiB. SHA-256 checks consistency only and is not a tamper-proof signature.

## Preview a rollback {#preview}

Click **Rollback** in snapshot history to preview and view the config diff automatically, or call the API with an admin token (`RT_BASE` must include any deployment subpath):

```bash
curl --fail-with-body -X POST \
  "$RT_BASE/api/executors/$EXECUTOR_ID/rollback/preview" \
  -H "Authorization: Bearer $RT_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"snapshot_id": 42, "include_diff": true}'
```

Omitting `snapshot_id` previews the latest snapshot only. Verify `snapshot_valid: true`, `integrity_status: verified`, and an untruncated `configuration_diff` with `review_fingerprint` (check `validation_error` on failure). Previews are read-only and do not guarantee image availability.

Submit the explicit `snapshot_id` and latest `review_fingerprint` to `POST /api/executors/{id}/rollback`. Checks re-run at submission and execution; re-preview if live state changes.

## Recover a target {#rollback}

1. Pause automatic policies that could start new updates and check live state.
2. Confirm the application supports downgrade and back up affected data.
3. Review the preview scope and diff, then enter the executor name to confirm.
4. Check task results and verify application health independently.

Platform notes: Portainer replica snapshots restore only the bound service while whole-stack recovery requires matching live and saved bindings; Kubernetes snapshots may restore the full `spec` (verify UID and digests, or use cluster revisions when no snapshot exists); Helm uses `helm history` and `helm rollback`; remote Compose over SSH follows the [project recovery flow](executors.md#ssh-compose). Instance database recovery is covered in [Backup recovery](../operations/backup-and-upgrade.md#restore).
