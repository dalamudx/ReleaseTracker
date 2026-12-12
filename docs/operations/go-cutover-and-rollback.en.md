---
title: Upgrade from 1.1.19 to Go
---

# Upgrade from 1.1.19 to Go

Use this procedure only when moving from Python 1.1.19 to the Go image. For a new instance, see [Installation](../getting-started/installation.md). For later releases, see [Routine upgrades](backup-and-upgrade.md#upgrade).

!!! warning "Run only one instance at a time"
    Stop the old instance before starting the new one. Blocking inbound traffic does not stop background jobs. Never let both versions consume the same queue.

## Before the switch {#prepare}

1. Record the old image digest, deployment configuration, selected versions and pending tasks. Pull and pin the tested Go image in advance. Keep the old image.
2. Check Docker and Podman TCP connections. For a direct IP connection, the server certificate must list that address as an IP SAN. Otherwise, use a matching DNS name or reissue the certificate.
3. Pause repository webhooks and manual updates. Wait for deployments, restores and readiness checks to finish. If a remote change is uncertain, verify it before proceeding.
4. Download an [instance backup](backup-and-upgrade.md#online-backup). Stop the old instance, take an [offline directory backup](backup-and-upgrade.md#backup) and verify that `releases.db` and `system-secrets.json` form a usable pair. **Leave the old instance stopped.**

## Switch and verify {#cutover}

These examples use the [installation guide's Compose service](../getting-started/installation.md#2-docker). Set `image` to the pinned Go image. Keep the original data mount and `command: migrate-and-serve`.

```bash
docker compose run --rm releasetracker audit-database
```

If the audit fails, [investigate database relationships](backup-and-upgrade.md#prune-orphans) before starting the service. If you still use legacy policy variables, [import them once](backup-and-upgrade.md#entry-commands) before startup.

```bash
docker compose up -d --wait releasetracker
```

Wait for `/api/health/ready` to return `200`. Sign in and check credentials, selected versions and digests, pending approvals and notification history. Resume traffic only after ruling out duplicate deployments and notifications.

## When to stop and roll back {#rollback}

Stop Go and preserve its data if you see duplicate writes, decryption or database errors, or unexpected target digests. **Restoring the database does not undo remote changes.**

| Situation | Action |
| --- | --- |
| No external writes and the database and keys are still compatible with 1.1.19 | After stopping Go, start the old image. If index migration `20261020000001` was applied, 1.1.19 will refuse to start. Do not just change the image or edit migration records. |
| Migrations ran, remote writes are possible or compatibility is uncertain | Check the live images, Helm revisions or Compose configuration. Use the old image to [restore the pre-upgrade ZIP into a new directory](backup-and-upgrade.md#restore). Keep the old volume. |

For a 1.1.19 ZIP restore, keep the mounts and arguments in the offline example. Replace `releasetracker restore-backup` with `--entrypoint python releasetracker -m releasetracker.cli restore-backup`. Do the same for `inspect-backup`. Verify remote state and tasks before resuming. Request any remaining updates again rather than replaying old tasks.
