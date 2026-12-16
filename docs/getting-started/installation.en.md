---
title: Installation and first run
---

# Installation and first run {#installation}

For a new instance, use Docker Compose or Docker below. Already have data? Follow the [upgrade steps](../operations/backup-and-upgrade.md#upgrade) first.

## Requirements {#1-prerequisites}

- The official image supports `linux/amd64`. The service listens on port `8000`.
- Persist a writable data directory at `/app/backend/data`; it holds the database, key file and the `backups` directory.
- Run one instance; do not share the data directory between active replicas.
- Allow outbound access to the upstream services you track.
- The image runs as root and existing volumes may be root-owned; back up and migrate volume permissions before switching to non-root.

::: warning Keep the database and keys
Reuse the data directory when recreating containers. Losing `system-secrets.json` makes encrypted credentials unreadable.
:::

## Start the container {#2-docker}

These examples listen on the host loopback address only, for local access or a reverse proxy on the same host. For remote access configure an [HTTPS proxy](../operations/reverse-proxy.md) first; do not expose the management port directly.

For Docker Compose, save the following as `compose.yml`. Skip this step if you use `docker run`.

```yaml
services:
  releasetracker:
    image: ghcr.io/dalamudx/releasetracker:latest
    container_name: releasetracker
    ports:
      - "127.0.0.1:8000:8000"
    volumes:
      - ./data:/app/backend/data
    restart: unless-stopped
    command: migrate-and-serve
```

::: code-group

```bash [Docker Compose]
mkdir -p ./data
docker compose up -d
```

```bash [Docker run]
mkdir -p ./data
docker run -d \
  --name releasetracker \
  -p 127.0.0.1:8000:8000 \
  -v "$(pwd)/data:/app/backend/data" \
  --restart unless-stopped \
  ghcr.io/dalamudx/releasetracker:latest migrate-and-serve
```

:::

Keep `migrate-and-serve` for installs and upgrades. The default [entry command](../operations/backup-and-upgrade.md#entry-commands){#entry-commands}, `serve`, skips migrations. Replace `latest` with a tested release in production.

## First login {#3-first-login}

1. Copy the latest setup code from the startup log:

    ```bash
    docker logs releasetracker 2>&1 | grep "Setup code:" | tail -1
    ```

2. Open <http://localhost:8000>, enter the code and set a password for `admin` (at least 8 characters, up to 72 bytes).
3. Select **Complete setup** to go straight to the dashboard.

![Set the administrator password on first run](../images/admin-setup-en.png)

The code is only for initial setup and expires after 30 minutes. Restarting before setup generates a new code and invalidates the old one. Restrict access to logs. Existing installations keep their accounts on upgrade. For a forgotten password, use the [local recovery command](../operations/accounts-and-oidc.md#password-recovery).

## First version check {#4-quick-start}

1. Create a **Tracker** with a GitHub source, for example `cli/cli`.
2. Enable the `stable` release channel, select Release, and keep the default fetch settings.
3. Save and run a manual check; confirm that versions, sources and release notes appear.

Public sources work anonymously; add credentials if rate-limited. See [Trackers and version rules](../guides/trackers.md) for filtering.

## Kubernetes deployment and resources {#kubernetes-probes}

Use a single-replica Deployment (`replicas: 1`) with the `Recreate` strategy so the old and new instances never share the data volume at the same time. Example container resources:

```yaml
resources:
  requests:
    cpu: 100m
    memory: 256Mi
  limits:
    cpu: "1"
    memory: 512Mi
```

## Global settings {#environment}

Start with the defaults. For public access or OIDC, set the public base URL (including any subpath) under **System Settings → Basic Environment**. Configure [trusted reverse proxies](../operations/reverse-proxy.md) as needed.

## Sign-in and session security {#security}

- Setup and sign-in share a limit of 20 failed attempts per client address and 100 globally per minute. Wait before trying again if you reach the limit.
- Browser sessions use HttpOnly cookies and CSRF protection. HTTPS enables `Secure` and the `__Host-` prefix.

## Next steps {#10-next-steps}

- Tracking only: [Notifications](../guides/notifications.md).
- Updating services: [Credentials and deployment environments](../guides/deployment-environments.md) → [Executors](../guides/executors.md).
- [Data directory and backups](../operations/backup-and-upgrade.md#backup){#5-data-directory-layout}.
- [Reverse proxy and sub-paths](../operations/reverse-proxy.md){#6-reverse-proxy-optional-but-recommended}.
- [Upgrade the instance](../operations/backup-and-upgrade.md#upgrade){#7-upgrades}.
- [Local development](https://github.com/dalamudx/ReleaseTracker/blob/main/README.en.md#development-commands){#8-local-development}.
- [Deployment troubleshooting](../reference/troubleshooting.md){#9-common-deployment-issues}.
