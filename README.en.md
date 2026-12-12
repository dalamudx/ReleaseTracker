<div align="center">

<img src="docs/assets/logo.svg" alt="" width="80" height="80">

# ReleaseTracker

**Release tracking and controlled updates for container services across platforms.**

Track Git releases, OCI images, and Helm charts in one place. Stop at release alerts, or update Docker, Podman, Portainer, Kubernetes, Helm, and SSH Compose services with policies, approvals, and maintenance windows.

[![Release](https://img.shields.io/github/v/release/dalamudx/ReleaseTracker?label=release)](https://github.com/dalamudx/ReleaseTracker/releases/latest)
[![CI](https://github.com/dalamudx/ReleaseTracker/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/dalamudx/ReleaseTracker/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-20232A?logo=react)
[![GPL-3.0](https://img.shields.io/badge/license-GPL--3.0-blue)](LICENSE)

[Quick start](#quick-start) · [Documentation](https://dalamudx.github.io/ReleaseTracker/en/) · [Screenshots](FEATURES.md) · [Releases](https://github.com/dalamudx/ReleaseTracker/releases) · [简体中文](README.md)

</div>

![Dashboard with seven-day release trends, channel totals and recent releases](docs/images/dashboard.en.png)

## Why ReleaseTracker?

| What you want | How ReleaseTracker handles it |
| --- | --- |
| Get notified when new versions ship | Set up trackers and notifiers only — no server or cluster access required. |
| Know when floating tags like `latest` point to a new build | Compare image digests to detect upstream rebuilds even when the tag stays unchanged. |
| Auto-apply patches, review larger or risky upgrades | Set a patch-only or minor-and-patch policy; out-of-range upgrades, downgrades, and config drift pause for diff review. |
| Schedule overnight updates, expedite urgent fixes | Configure timezone-aware maintenance windows, and use **Run now** on an eligible queued deployment when needed. |
| Manage mixed container platforms without exposing Docker TCP | Connect local/TLS Docker and Podman, Portainer, Kubernetes/Helm, or remote Compose hosts over SSH (with optional jump host). |
| Verify services come up healthy and keep a recovery path | Run persistent post-update readiness probes and periodic read-only health watches; keep checksummed snapshots for previewed manual recovery. |

## Features

- 🔍 **Multi-source tracking and rules**: Group GitHub, GitLab, Gitea (with webhook triggers), OCI registries, and Helm charts per project; filter by release channel, regex rules, and custom version ordering, with digest-level tracking and provider-native timestamps.
- 🚀 **Cross-platform orchestration**: Update Docker / Podman (single containers and Compose groups), Portainer standalone stacks, Kubernetes workloads, Helm releases, and remote SSH Compose projects manually, on discovery, in maintenance windows, or via queued **Run now** with persistent concurrency and lock controls.
- 🛡️ **Version policies and pre-write guardrails**: Limit automatic updates to patch or minor ranges and require review for downgrades or indeterminate changes; inspect configuration fingerprints and diffs on first adoption, drift, or ownership checks before writing.
- 🩺 **Readiness checks, health watch, and recovery**: Verify updates with runtime checks, Helm status, or HTTP/TCP probes (plus Kubernetes image-pull grace periods) and optional post-deploy read-only watches; retain SHA-256-verified snapshots for pre-flight diffing and manual rollback.
- 🔔 **Flexible notifications**: Deliver to generic webhooks, WeCom, Feishu, DingTalk, Discord, Slack, and Telegram with customizable Jinja templates, phrase dictionaries, live redacted previews, SSRF protection, and persistent retries.
- ⚙️ **Self-hosted operations**: Single Go binary with SQLite; bilingual UI (English/Chinese), dark mode, single-admin OIDC binding, encrypted credentials with key rotation, pre-migration and scheduled online backups, and Prometheus metrics.

## Feature screenshots

| Trackers and current versions | Executors and update policies |
| :---: | :---: |
| ![Image source, version and digest](docs/images/trackers.en.png) | ![Service bindings, update modes and recent runs](docs/images/executors.en.png) |
| **Deployment review** | **Release history** |
| ![Review the nginx image change before approval](docs/images/task-approval.en.png) | ![Filter past releases by tracker, channel and release type](docs/images/history.en.png) |

Screenshots use sample data. [Full screenshot gallery](FEATURES.md) · [Deployment approval](https://dalamudx.github.io/ReleaseTracker/en/guides/executors/#approval)

## How it works

```mermaid
flowchart TD
    A[Git releases] --> C[Trackers: channels, regex, and digest checks]
    B[OCI images & Helm charts] --> C
    C --> D[Release history and alerts]
    C -->|Images & charts only| E[Queue by policy & maintenance window]
    E --> F[Pre-write checks, drift guard, and approval]
    F --> G[Capture snapshot & update target]
    G --> H[Persistent readiness probes & health watch]
    H --> I[Result alerts / previewed manual recovery]
```

- **Tracking works standalone**: Use trackers and notifiers without executors or runtime credentials.
- **Run now keeps all guardrails**: Prioritizes the queued task and skips its maintenance window once without changing the target or executor config, and never bypasses approvals, concurrency limits, or resource locks.
- **No blind automatic rollback**: Failed updates or probes mark the run as failed or degraded per policy; rollbacks always require operator pre-flight review.

## Supported sources and targets

| Source | Tracking and alerts | Deployment targets |
| --- | :---: | --- |
| GitHub, GitLab, and Gitea releases | ✓ | Tracking and alerts only |
| OCI container images | ✓ | Docker/Podman containers & Compose, Portainer stacks, Kubernetes workloads, SSH Compose |
| Helm charts | ✓ | Helm releases |

| Platform | Supported targets | Update & recovery |
| --- | --- | --- |
| Docker / Podman | Single containers and Compose service groups | Recreate from inspected config; snapshot-based manual rollback |
| Portainer | Bound services in standalone stacks | Update bound service via Portainer API; scoped snapshot recovery |
| Kubernetes | Deployments, StatefulSets, and DaemonSets | Patch container image & pull policy when needed; snapshot or revision rollback |
| Helm | Existing Helm releases | Verify chart digest and run `helm upgrade --reuse-values`; `helm rollback` recovery |
| SSH | Docker or Podman Compose projects on remote hosts | In-place update or dedicated override file; config file restore |

- **Repository webhooks**: GitHub, GitLab, Gitea, and Forgejo (release events and successful Actions runs, fetch-trigger only).
- **Notifications**: Generic webhooks, WeCom, Feishu, DingTalk, Discord, Slack, and Telegram.

> [!NOTE]
> Failed updates and health checks never trigger automatic rollback. Snapshot and recovery boundaries [vary by platform](https://dalamudx.github.io/ReleaseTracker/en/reference/support/#runtimes) and do not replace volume or application data backups.

## Quick start

These instructions are for a **new installation** on `linux/amd64` and bind to localhost only. For an existing instance, see [Backup and upgrade](https://dalamudx.github.io/ReleaseTracker/en/operations/backup-and-upgrade/#upgrade) or [Switching from 1.1.19 to Go](https://dalamudx.github.io/ReleaseTracker/en/operations/go-cutover-and-rollback/).

### 1. Start the service

In an empty directory, run the Docker command below **or** use the Compose example.

The published `latest` image may not include features from this branch. To try this checkout, run `docker build -t releasetracker:local .` at the repository root first, then replace the image name in either example with `releasetracker:local`.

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
> Run one instance and keep `migrate-and-serve`. Reuse the volume mounted at `/app/backend/data` when recreating the container. Back up the database and `system-secrets.json` together. In production, pin a tested image version and use an [HTTPS reverse proxy](https://dalamudx.github.io/ReleaseTracker/en/operations/reverse-proxy/) for remote access.

### 2. Sign in

Read the one-time password for `admin` from the first startup log:

```bash
docker logs releasetracker 2>&1 | grep "one-time bootstrap admin password"
```

Open <http://localhost:8000>, sign in and change the password immediately under **User Settings → Security**. The bootstrap password appears only on first initialization. Restrict access to the logs.

### 3. Check your first project

Create a **Tracker** with `cli/cli` as a GitHub source. Enable the `stable` channel and select Release. Save and run a manual check to see versions and release notes.

Next, [subscribe to notifications](https://dalamudx.github.io/ReleaseTracker/en/guides/notifications/). To update a service, add an OCI image or Helm chart source, [connect a runtime](https://dalamudx.github.io/ReleaseTracker/en/guides/runtime-connections/) and [bind an executor](https://dalamudx.github.io/ReleaseTracker/en/guides/executors/).

## Documentation

| Get started | Guides | Operations |
| --- | --- | --- |
| [Installation and first run](https://dalamudx.github.io/ReleaseTracker/en/getting-started/installation/) | [Trackers and version rules](https://dalamudx.github.io/ReleaseTracker/en/guides/trackers/) | [Backup, upgrade and restore](https://dalamudx.github.io/ReleaseTracker/en/operations/backup-and-upgrade/) |
| [Runtime connections](https://dalamudx.github.io/ReleaseTracker/en/guides/runtime-connections/) | [Executors and update policies](https://dalamudx.github.io/ReleaseTracker/en/guides/executors/) | [Reverse proxy](https://dalamudx.github.io/ReleaseTracker/en/operations/reverse-proxy/) |
| [Support matrix](https://dalamudx.github.io/ReleaseTracker/en/reference/support/) | [Health checks and rollback](https://dalamudx.github.io/ReleaseTracker/en/guides/health-and-rollback/) | [Administrator and OIDC](https://dalamudx.github.io/ReleaseTracker/en/operations/accounts-and-oidc/) |
| [Screenshots](FEATURES.md) | [Notifications](https://dalamudx.github.io/ReleaseTracker/en/guides/notifications/) | [Troubleshooting](https://dalamudx.github.io/ReleaseTracker/en/reference/troubleshooting/) |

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

<details>
<summary>Local development, tests, builds and migrations</summary>

The frontend waits up to 60 seconds for the API by default. Set `DEV_BACKEND_WAIT_TIMEOUT_SECONDS` to change the timeout. For UI-only work, run `npm --prefix frontend run dev:ui`. The development database and `backups` directory live in `backend/data`.

```bash
make test
make lint
make build
make dbmate-migrate
```

Run `make version VERSION=x.y.z` to synchronize version metadata or `make help` to list commands. When overriding `DBMATE_VERSION` or `HELM_VERSION` in an image build, supply the matching `*_SHA256_AMD64` or `*_SHA256_ARM64`.

</details>

<details>
<summary>Documentation and release checks</summary>

### Documentation maintenance

Maintain Chinese `.md` and English `.en.md` pages together. Register new pages in `mkdocs.yml`, give each fact one primary home and preserve legacy anchors. Use screenshots in guides only when text alone is unclear.

```bash
python -m pip install -r docs-requirements.txt
python -m unittest discover -s scripts/tests -p 'test_check_docs.py'
mkdocs build --strict --site-dir site
python scripts/check_docs.py --site-dir site
```

Checks cover translation pairs, navigation, internal links, images and legacy anchors. Review the support matrix and examples when behavior changes. See [CI](.github/workflows/ci.yml) and the [release workflow](.github/workflows/release.yml) for dependency audits, SBOMs and publishing.

</details>

[Releases](https://github.com/dalamudx/ReleaseTracker/releases) · [Report an issue](https://github.com/dalamudx/ReleaseTracker/issues)

## Special thanks

[![LINUX.DO](https://img.shields.io/badge/LINUX.DO-Community-blue)](https://linux.do)

## License

[GPL-3.0](LICENSE)
