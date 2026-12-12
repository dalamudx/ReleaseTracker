---
title: Backup, upgrade, and keys
---

# Backup, upgrade, and keys

Examples use the `releasetracker` service and `./data` mount from the [installation guide](../getting-started/installation.md). Record the image digest and deployment configuration before upgrading.

## Online backup {#online-backup}

Under **System Settings → Instance backups**, create and download a ZIP. It contains `releases.db`, `system-secrets.json` and a checksum manifest. Backups cannot run during key rotation. Use an [offline backup](#backup) if the database exceeds 2 GiB or the snapshot takes over 120 seconds.

!!! warning "Backups are not encrypted"
    The ZIP contains credentials, sessions and keys. Download over HTTPS and keep an encrypted off-host copy. Back up environment variables, external mounts, Kubernetes Secrets and application data separately.

## Retention and cleanup {#backup-lifecycle}

Archives are stored in `backups/` under the data directory. Configure **System Settings → Storage & Retention → Backup policy**:

- **Retention** (default 7): cleanup runs after a successful backup and skips files in use for downloads or restores. To delete an archive, confirm its name. At least one must remain.
- **Automatic interval** (default `0`, off): measured from the latest archive. If none exists or a backup is due, the next scheduler check starts one. After two missed intervals, the page shows an overdue warning.

## Online import {#online-import}

Under **Instance backups**, choose a trusted ZIP and select **Online import**. The server validates the files, database, schema and paired keys, then lists the archive with its original timestamp. **Import does not replace live data.** If upload fails, check the reverse proxy’s request size limit.

## Online restore {#managed-restore-assessment}

Online restore is enabled by default. Restart after changing `system.online_restore`. Use one instance on a local file system with file locking. The database and keys cannot be symlinks. If the service cannot start, use [offline restore](#restore).

1. Under **Instance backups**, choose an archive and select **Restore online**. Check the timestamp, version and fingerprint. Enter the full filename within 10 minutes to confirm.
2. Resolve active deployments, restores, downloads or tasks requiring attention before retrying. Writes may return `503` during maintenance.
3. The service waits for active work to finish, saves a safety copy and replaces the database and keys. The separate safety copy lasts until the next restore. Startup handles interrupted restores first, even if online restore is disabled.
4. Sign in with the account from the backup. Check remote versions, executor settings and pending targets, then select **Review restored state**. Scheduling and notifications remain paused until then. Old sessions, pending tasks, approvals and queued notifications stay revoked.

Restoring an instance does not roll back applications. See [Health checks and rollback](../guides/health-and-rollback.md) to undo a deployment.

## Migrating from a custom data path {#custom-path}

`RELEASETRACKER_DB_PATH` is retired. The container defaults to `/app/backend/data`. If you set `RELEASETRACKER_DATA_DIR`, use the same directory for the service and maintenance commands.

1. Stop the old instance and back up its directory. Keep any `-wal` file next to the original database. Close all database connections.
2. Substitute the original database path in `sqlite3 'file:/path/to/original.db?mode=rw' 'PRAGMA wal_checkpoint(TRUNCATE);'`. Continue only if it succeeds and the first result column is `0`.
3. Copy the database to an empty data directory as `releases.db`, along with its matching `system-secrets.json` and `backups/`. Check the mount, remove `RELEASETRACKER_DB_PATH` and keep the original directory for rollback.

## Offline directory backup {#backup}

Stop the instance before archiving the entire directory. Never copy a live database and WAL separately.

```bash
docker compose stop releasetracker
umask 077
mkdir -p ./backups
tar -czf "./backups/releasetracker-$(date +%Y%m%d-%H%M%S).tar.gz" ./data
```

Verify the archive contains `data/releases.db` and `data/system-secrets.json`. Run `docker compose start releasetracker` unless you are upgrading. Without Compose, use `docker stop` and `docker start`.

## Upgrade {#upgrade}

For Python 1.1.19, follow the [Go upgrade guide](go-cutover-and-rollback.md). For routine upgrades, back up first and wait for deployments and restores to finish. Replace `latest` with a tested release. Keep `migrate-and-serve` and the original data mount.

=== "Docker Compose"

    After changing the image version in `compose.yml`, run:

    ```bash
    docker compose pull releasetracker
    docker compose stop releasetracker
    docker compose up -d releasetracker
    docker compose logs --tail=100 releasetracker
    ```

=== "Docker run"

    Pull the new image and recreate the container, keeping any Socket mounts, network and security options:

    ```bash
    docker pull ghcr.io/dalamudx/releasetracker:latest
    docker stop releasetracker && docker rm releasetracker
    docker run -d \
      --name releasetracker \
      -p 127.0.0.1:8000:8000 \
      -v "$(pwd)/data:/app/backend/data" \
      --restart unless-stopped \
      ghcr.io/dalamudx/releasetracker:latest migrate-and-serve
    docker logs --tail=100 releasetracker
    ```

After startup, sign in and check configuration, a manual version check and run history. `docker pull` alone does not switch an existing container to the new image.

## Restore an instance {#restore}

Stop all instances and keep the current data directory. To downgrade, use the pre-upgrade backup and matching image. Changing only the image tag is not enough.

**Directory backup:** extract into an empty directory. Check accounts, tasks and remote state before mounting the restored `data/` with the matching image. A directory restore does not automatically revoke old tasks.

**ZIP backup:** use a compatible Go image. Place the trusted archive at `./backups/BACKUP.zip`. Create only the parent `./restore`; the destination `new-data` must not exist. The `--confirm-stopped` flag does not stop the service for you.

```bash
mkdir -p ./restore
docker compose run --rm -v "$PWD/backups:/backups:ro" releasetracker \
  inspect-backup /backups/BACKUP.zip
```

After validation succeeds, run:

```bash
docker compose run --rm -v "$PWD/backups:/backups:ro" -v "$PWD/restore:/restore" \
  releasetracker restore-backup /backups/BACKUP.zip \
  --destination /restore/new-data --confirm-stopped
```

Mount `./restore/new-data` at `/app/backend/data`, start the service and complete the last step of [online restore](#managed-restore-assessment). Alternatively, with the service stopped and the new directory mounted, run `docker compose run --rm releasetracker acknowledge-restore --confirm-reviewed`. Resume only after checking remote state.

## Rotate keys {#keys}

| Key | Effect |
| --- | --- |
| Session signing key | Existing sessions become invalid and users must sign in again |
| Data encryption key | Re-encrypts stored encrypted fields; rotation is refused if any data cannot be decrypted |

Use **System Settings → Security Keys** and take a backup before and after. If rotation is interrupted, keep the original data and key files and check the logs; never delete key fields manually.

## Image entry commands {#entry-commands}

| Command | Purpose |
| --- | --- |
| `migrate-and-serve` | Install or upgrade: migrate, then start |
| `serve` | Image default: start without migrating |
| `migrate` | Migrate only. Stop other instances first |
| `healthcheck` | Check whether the running service is ready |
| `import-legacy-settings` | Import unset policies from legacy environment variables once |

By default, pending migrations on an existing database first back up the database and keys. A backup failure stops migration. `make dbmate-migrate` uses the same check. Disable `system.pre_migration_backup` only if you have another verified backup. The change applies to the next migration. Do not edit tables manually. See [Startup troubleshooting](../reference/troubleshooting.md#startup).

**Import legacy settings:** stop the old instance. Give the new image access to the existing database, keys and all legacy policy variables, then run `docker compose run --rm releasetracker import-legacy-settings`. Saved values win. After a successful import, rerunning the command will not pick up missed variables. Verify settings before removing the old variables.

## Prune historical orphans {#prune-orphans}

Regular backups prune known orphan rows only in the archive copy. See `pruned_orphans` in the manifest for counts. Preview repairs before changing the live database:

```bash
docker compose run --rm releasetracker prune-orphans --dry-run
```

Check the result, stop all instances and make sure no keys are rotating. Then run:

```bash
docker compose run --rm releasetracker prune-orphans --confirm-stopped
docker compose run --rm releasetracker audit-database
```

Cleanup first saves the original database and keys. Unknown corruption triggers a rollback. Migration `20261012000001` handles known orphans automatically. Its pre-migration backup retains the original rows and may need offline repair before restore.

## Metrics {#metrics}

Generate and save a metrics scrape token under **System Settings → Network Configuration**. Send `Authorization: Bearer <token>` with `GET /metrics`. After you revoke the token and save, the endpoint returns `404`. Scrape every 60 seconds over an internal network.

```yaml
scrape_configs:
  - job_name: releasetracker
    scrape_interval: 60s
    metrics_path: /metrics
    authorization:
      type: Bearer
      credentials_file: /etc/prometheus/secrets/releasetracker-metrics-token
    static_configs:
      - targets: [releasetracker.infra.svc:8000]
```

All metrics are gauges prefixed with `releasetracker_`; labels never contain URLs, credentials or IDs. Do not apply `rate()` to them.

| Metric | Meaning |
| --- | --- |
| `tasks` | Tasks by type and state |
| `task_oldest_pending_seconds` | Wait time of the oldest queued task |
| `task_attempts_24h` / `task_attempt_duration_seconds_24h` | Completed attempts and total duration in the last 24 h |
| `task_errors_24h` | Errors in the last 24 h by bounded category (including TLS/security) |
| `fetch_runs_24h` | Source fetch results in the last 24 h |
| `notification_outbox` / `notification_oldest_pending_seconds` | Notification queue state |
| `backup_last_success_timestamp_seconds` / `backup_failures` | Backup state (failure count resets on restart) |

Example alerts: `releasetracker_tasks{state="needs_attention"} > 0` or `releasetracker_notification_oldest_pending_seconds > 600` for 5 minutes. Queue waits include maintenance windows, so long waits are not necessarily failures.
