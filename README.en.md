<div align="center">

<img src="docs/assets/logo.svg" alt="" width="80" height="80">

# ReleaseTracker

**Track releases in one place. Choose when your self-hosted services update.**

Follow Git releases, container images and Helm charts. Get notified when a version changes, or schedule updates for the services you manage.

[![Release](https://img.shields.io/github/v/release/dalamudx/ReleaseTracker?label=release)](https://github.com/dalamudx/ReleaseTracker/releases/latest)
[![CI](https://github.com/dalamudx/ReleaseTracker/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/dalamudx/ReleaseTracker/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-20232A?logo=react)
[![GPL-3.0](https://img.shields.io/badge/license-GPL--3.0-blue)](LICENSE)

[Quick start](#quick-start) · [Documentation](https://dalamudx.github.io/ReleaseTracker/en/) · [Screenshots](FEATURES.md) · [Releases](https://github.com/dalamudx/ReleaseTracker/releases) · [简体中文](README.md)

</div>

![Dashboard with seven-day release trends, channel totals and recent releases](docs/images/dashboard.en.png)

## Why ReleaseTracker?

| What you want | How to set it up |
| --- | --- |
| Get an alert when a stable release ships | Configure a tracker and a notifier. No access to your servers is required. |
| Know when `latest` points to a different build | Compare image digests to detect changes even when the tag stays the same. |
| Apply patches automatically but review larger upgrades | Choose a patch-only policy. Review changes outside that range in the task queue. |
| Schedule overnight updates but apply an urgent fix sooner | Set a maintenance window, then choose **Run now** on an eligible queued deployment. |

## Features

- 🔍 **Release tracking**: Group sources by project, check on a schedule or via repository webhooks, and keep release history and notes.
- 🎯 **Version selection**: Use release channels and tag patterns to separate stable, prerelease, beta and canary builds.
- 🚀 **Update scheduling**: Deploy manually, on discovery or during a maintenance window. A persistent queue enforces concurrency limits and resource locks.
- 🛡️ **Deployment safeguards**: Review the plan before adopting a target, applying changes after configuration drift or exceeding a version policy. Verify readiness with runtime checks, HTTP or TCP probes.
- 🔔 **Notifications**: Subscribe to release and deployment events and customize messages with Jinja templates.
- ⚙️ **Instance management**: English and Chinese UI, dark mode, OIDC, encrypted credentials, key rotation, online backups, restore and Prometheus metrics.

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
    A[Git releases] --> C[Trackers select versions by channel]
    B[OCI images and Helm charts] --> C
    C --> D[Release history and alerts]
    C -->|Images and charts only| E[Queue updates by policy]
    E --> F[Run checks and obtain required approvals]
    F --> G[Deploy and check readiness]
    G --> H[Run history and notifications]
```

**Run now** prioritizes the original task and skips its maintenance window once. It preserves the target and executor settings. Approvals, concurrency limits and resource locks still apply. If the target changes, refresh the queue and review the new task.

## Supported sources and targets

| Source | Tracking and alerts | Deployment targets |
| --- | :---: | --- |
| GitHub, GitLab and Gitea releases | ✓ | Tracking only |
| OCI container images | ✓ | Containers, Compose services, Portainer stacks and Kubernetes workloads |
| Helm charts | ✓ | Helm releases |

| Platform | Supported targets |
| --- | --- |
| Docker / Podman | Individual containers and groups of Compose services |
| Portainer | Bound services in standalone stacks |
| Kubernetes | Deployments, StatefulSets and DaemonSets |
| Helm | Existing Helm releases |
| SSH | Docker or Podman Compose projects on remote hosts |

**Notifications**: Generic webhooks, WeCom, Feishu, DingTalk, Discord, Slack and Telegram.

> [!NOTE]
> Failed updates and health checks never trigger automatic rollback. Snapshot and manual recovery options [vary by platform](https://dalamudx.github.io/ReleaseTracker/en/reference/support/#runtimes). They do not replace application data backups.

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
