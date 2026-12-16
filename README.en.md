<div align="center">

<img src="docs/assets/release-tracker.svg" alt="" width="80" height="80">

# ReleaseTracker

**Release tracking and controlled updates for container services across platforms.**

Track Git releases, OCI images, and Helm charts in one place. Stop at alerts, or safely update Docker, Podman, Portainer, Kubernetes, and Helm services.

[![Release](https://img.shields.io/github/v/release/dalamudx/ReleaseTracker?label=release&style=flat-square)](https://github.com/dalamudx/ReleaseTracker/releases/latest)
[![CI](https://img.shields.io/github/actions/workflow/status/dalamudx/ReleaseTracker/ci.yml?branch=main&label=CI&style=flat-square)](https://github.com/dalamudx/ReleaseTracker/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white&style=flat-square)
![React](https://img.shields.io/badge/React-19-20232A?logo=react&style=flat-square)
[![GPL-3.0](https://img.shields.io/badge/license-GPL--3.0-blue?style=flat-square)](LICENSE)

[Quick start](#quick-start) · [Documentation](https://dalamudx.github.io/ReleaseTracker/en/) · [Screenshots](FEATURES.en.md) · [Releases](https://github.com/dalamudx/ReleaseTracker/releases) · [简体中文](README.md)

</div>

![Dashboard with pending approvals, unresolved failures, seven-day release trends, recent releases and executions](docs/images/dashboard-overview-en.png)

## Why ReleaseTracker?

| Need | How it works |
| --- | --- |
| Release alerts only | Configure trackers and notifiers — no server access needed. |
| Detect floating-tag rebuilds (`latest`) | Compare image digests even when the tag stays unchanged. |
| Auto-patch, review bigger upgrades | Set patch-only; out-of-range, downgrade, or drift pauses for approval. |
| Overnight schedule with urgent override | Use maintenance windows, or click **Run now** on a queued task. |
| Update remote hosts without Docker TCP | Manage remote Compose services over SSH (optional jump host). |

## Features

- 🔍 **Tracking & filtering**: Aggregate Git, OCI images, and Helm charts (with webhooks); filter by channels, regex, custom ordering, and digests.
- 🚀 **Cross-platform updates**: Update Docker / Podman (including remote Compose over SSH), Portainer, Kubernetes, and Helm manually, automatically, in maintenance windows, or via queued **Run now**.
- 🛡️ **Policies & approval**: Cap automatic updates by version range; require diff review before first adoption, downgrades, or config drift.
- 🩺 **Readiness & snapshots**: Verify updates with runtime, Helm, or HTTP/TCP probes plus optional health watches; keep verified snapshots for manual rollback.
- 🔔 **Notifications**: Send alerts to webhooks, WeCom, Feishu, DingTalk, Discord, Slack, and Telegram with Jinja templates and live preview.
- ⚙️ **Self-hosting**: One process and SQLite, with an English and Chinese UI, dark mode, single-admin OIDC, key rotation, online backups, and Prometheus metrics.

## Feature screenshots

| Trackers and current versions | Executors and update policies |
| :---: | :---: |
| ![Image source, version and digest](docs/images/tracker-list-en.png) | ![Service bindings, update modes and recent runs](docs/images/executor-list-en.png) |
| **Deployment review** | **Release history** |
| ![Review the nginx image change before approval](docs/images/deployment-approval-en.png) | ![Filter past releases by tracker, channel and release type](docs/images/release-history-en.png) |

Screenshots use sample data. [Full screenshot gallery](FEATURES.en.md) · [Deployment approval](https://dalamudx.github.io/ReleaseTracker/en/guides/executors/#approval)

## How it works

```mermaid
flowchart TD
    A[Git / OCI images / Helm charts] --> B[Trackers: filter & verify digests]
    B --> C[Release history & alerts]
    B --> D[Images & charts: queue by policy & window]
    D --> E[Pre-write checks & approval]
    E --> F[Snapshot & update target]
    F --> G[Readiness probes / watch & manual rollback]
```

**Run now** skips the current maintenance window once without changing the target or bypassing approvals, concurrency limits, or resource locks.

## Supported sources and targets

| Source | Tracking & alerts | Deployment targets |
| --- | :---: | --- |
| GitHub / GitLab / Gitea / Forgejo / Gitee / GitCode / CNB | ✓ | Tracking & alerts only |
| OCI container images | ✓ | Docker / Podman, Portainer, Kubernetes |
| Helm charts | ✓ | Helm releases |

| Platform | Supported targets & connections | Update & recovery |
| --- | --- | --- |
| Docker / Podman | Single containers and Compose groups (local socket, TLS, and remote Compose via SSH) | Recreate from inspected config or update Compose files over SSH; snapshot-based manual recovery |
| Portainer | Bound services in standalone stacks | Update bound service via Portainer API; scoped snapshot recovery |
| Kubernetes | Deployments, StatefulSets, DaemonSets | Patch images and pull policy as needed; restore bound images or the full `spec` from a snapshot |
| Helm | Existing Helm releases | Verify chart digest and run `helm upgrade`; verify the snapshot’s revision before `helm rollback` |

- **Repository webhooks**: GitHub, GitLab, Gitea, Forgejo (fetch-trigger only).
- **Notifications**: Generic webhooks, WeCom, Feishu, DingTalk, Discord, Slack, Telegram.

> [!NOTE]
> Failed updates and health checks never trigger automatic rollback; recovery always requires operator review. Snapshot and recovery boundaries vary by platform (see the [support matrix](https://dalamudx.github.io/ReleaseTracker/en/reference/support/#runtimes)) and do not replace application data backups.

## Quick start

These examples are for **new installations** and restrict access to localhost. For an existing instance, follow the [upgrade steps](https://dalamudx.github.io/ReleaseTracker/en/operations/backup-and-upgrade/#upgrade).

### 1. Start the service

In an empty directory, run the Docker command below **or** use the Compose example.

```bash
mkdir -p ./data
docker run -d \
  --name releasetracker \
  -p 127.0.0.1:8000:8000 \
  -v "$(pwd)/data:/app/backend/data" \
  --restart unless-stopped \
  ghcr.io/dalamudx/releasetracker:latest migrate-and-serve
```

<details>
<summary>Use Docker Compose instead</summary>

Save this as `compose.yml` and start the service in the same directory:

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

```bash
mkdir -p ./data
docker compose up -d
```

</details>

> [!IMPORTANT]
> Run only one instance. Keep `migrate-and-serve` and the `/app/backend/data` mount. In production, pin a tested image version and use an [HTTPS reverse proxy](https://dalamudx.github.io/ReleaseTracker/en/operations/reverse-proxy/) for remote access.

### 2. Sign in

Get the latest setup code from the startup log:

```bash
docker logs releasetracker 2>&1 | grep "Setup code:" | tail -1
```

Open <http://localhost:8000>, enter the code and set a password for `admin`. You’re signed in automatically. The code expires after 30 minutes. Restart the container to get a new one if needed. Restrict access to logs.

### 3. Check your first project

Create a **Tracker** with `cli/cli` as a GitHub source. Enable the `stable` channel and select Release. Save and run a manual check to see versions and release notes.

Next, [subscribe to notifications](https://dalamudx.github.io/ReleaseTracker/en/guides/notifications/). To update a service, add an OCI image or Helm chart source, [connect a runtime](https://dalamudx.github.io/ReleaseTracker/en/guides/deployment-environments/) and [bind an executor](https://dalamudx.github.io/ReleaseTracker/en/guides/executors/).

## Documentation

| Get started | Guides | Operations |
| --- | --- | --- |
| [Installation and first run](https://dalamudx.github.io/ReleaseTracker/en/getting-started/installation/) | [Trackers and version rules](https://dalamudx.github.io/ReleaseTracker/en/guides/trackers/) | [Backup, upgrade and restore](https://dalamudx.github.io/ReleaseTracker/en/operations/backup-and-upgrade/) |
| [Deployment environments](https://dalamudx.github.io/ReleaseTracker/en/guides/deployment-environments/) | [Executors and update policies](https://dalamudx.github.io/ReleaseTracker/en/guides/executors/) | [Reverse proxy](https://dalamudx.github.io/ReleaseTracker/en/operations/reverse-proxy/) |
| [Support matrix](https://dalamudx.github.io/ReleaseTracker/en/reference/support/) | [Health checks and rollback](https://dalamudx.github.io/ReleaseTracker/en/guides/health-and-rollback/) | [Administrator and OIDC](https://dalamudx.github.io/ReleaseTracker/en/operations/accounts-and-oidc/) |
| [Screenshots](FEATURES.en.md) | [Notifications](https://dalamudx.github.io/ReleaseTracker/en/guides/notifications/) | [Troubleshooting](https://dalamudx.github.io/ReleaseTracker/en/reference/troubleshooting/) |

## Architecture

One Go process serves the React and TypeScript frontend, handles API requests and schedules background jobs. SQLite stores configuration and run history. dbmate manages migrations. Each instance has one administrator and needs no external database or message broker.

## Development commands

Install Go 1.26+, Node.js 24, npm, Make and `dbmate` on `PATH`. Helm executors also require `helm`.

```bash
git clone https://github.com/dalamudx/ReleaseTracker.git
cd ReleaseTracker
make install
make dev
```

Frontend: <http://localhost:5173> · API: <http://localhost:8000>

On first startup, copy the code that follows `Setup code:` in the terminal running `make dev`. Enter it in the frontend to set the password for `admin`.

<details>
<summary>Local development, tests, builds and migrations</summary>

The frontend waits up to 60 seconds for the API by default. Set `DEV_BACKEND_WAIT_TIMEOUT_SECONDS` to change the timeout. For UI-only work, run `npm --prefix frontend run dev:ui`. The development database and `backups` directory live in `backend/data`.

```bash
make test
make lint
make build
make migrate
docker build -t releasetracker:local .
```

Run `make version VERSION=x.y.z` to synchronize version metadata or `make help` to list commands. When overriding `DBMATE_VERSION` or `HELM_VERSION` in an image build, supply the matching `*_SHA256_AMD64` or `*_SHA256_ARM64`.

Release notes are generated from commit titles since the previous version tag. Use prefixes such as `feat:`, `fix:` and `perf:`. Mark breaking changes with `!`, for example `feat(api)!:`. Merge commits are omitted. When squash merging, check the final commit title.

After fetching tags, run `node .github/scripts/release-notes.ts vX.Y.Z` from the repository root to preview the target release.

</details>

<details>
<summary>Maintaining and publishing the Wiki</summary>

Keep Chinese `page.md` and English `page.en.md` files in `docs/` in sync and preserve existing anchors. For new pages, add the page path and both titles to the [navigation configuration](.github/docs/navigation.ts).

Build and check the Wiki from the repository root with Node.js 24:

```bash
npm ci --prefix .github/docs --ignore-scripts
npm run build --prefix .github/docs
```

The [Docs workflow](.github/workflows/docs.yml) tests the checker, builds the VitePress site and checks translation pairs, navigation, internal links, images and legacy anchors on documentation PRs. Changes merged into `main` publish automatically to GitHub Pages.

If you change the checker, run `npm test --prefix .github/docs`. For application builds and releases, see [CI](.github/workflows/ci.yml) and the [release workflow](.github/workflows/release.yml).

</details>

[Releases](https://github.com/dalamudx/ReleaseTracker/releases) · [Report an issue](https://github.com/dalamudx/ReleaseTracker/issues)

## Special thanks

[![LINUX.DO](https://img.shields.io/badge/LINUX.DO-Community-blue?style=flat-square)](https://linux.do)

## License

[GPL-3.0](LICENSE)
