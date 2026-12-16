<div align="center">

<img src="docs/assets/release-tracker.svg" alt="" width="80" height="80">

# ReleaseTracker

**跨平台容器服务的版本追踪与受控更新。**

统一追踪 Git 发行版、OCI 镜像和 Helm Chart；可只收通知，也可按策略安全更新 Docker、Podman、Portainer、Kubernetes 和 Helm 服务。

[![Release](https://img.shields.io/github/v/release/dalamudx/ReleaseTracker?label=release&style=flat-square)](https://github.com/dalamudx/ReleaseTracker/releases/latest)
[![CI](https://img.shields.io/github/actions/workflow/status/dalamudx/ReleaseTracker/ci.yml?branch=main&label=CI&style=flat-square)](https://github.com/dalamudx/ReleaseTracker/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white&style=flat-square)
![React](https://img.shields.io/badge/React-19-20232A?logo=react&style=flat-square)
[![GPL-3.0](https://img.shields.io/badge/license-GPL--3.0-blue?style=flat-square)](LICENSE)

[快速开始](#快速开始) · [在线文档](https://dalamudx.github.io/ReleaseTracker/) · [功能截图](FEATURES.md) · [版本发布](https://github.com/dalamudx/ReleaseTracker/releases) · [English](README.en.md)

</div>

![仪表盘：待审批事项、未解决的失败、七天发布趋势、最近发布和执行](docs/images/dashboard-overview-zh.png)

## 为什么使用 ReleaseTracker？

| 需求 | 做法 |
| --- | --- |
| 只收新版本提醒 | 只配追踪器和通知器，无需任何服务器权限。 |
| 识别 `latest` 等浮动标签更新 | 按镜像摘要对比，标签不变也能发现新构建。 |
| 补丁自动更，大版本先审 | 设为「仅补丁」；超范围、降级或配置漂移先审差异。 |
| 夜间定时更，紧急修复提前 | 配维护窗口；急需提前时在队列点「立即执行」。 |
| 免暴露 Docker 端口管远程服务 | 支持经 SSH（可选跳板机）更新远程 Compose 服务。 |

## 功能特性

- 🔍 **版本追踪与筛选**：聚合 Git、OCI 镜像与 Helm Chart（支持 Webhook），按渠道、正则、自定义排序与摘要精准追踪。
- 🚀 **跨平台更新编排**：支持 Docker / Podman（含经 SSH 管理的远程 Compose）、Portainer、Kubernetes 与 Helm；支持手动、自动、维护窗口及队列「立即执行」。
- 🛡️ **策略与写前审批**：按版本范围控自动更新，降级、配置漂移或首次纳管前核对配置差异，批准后再写入。
- 🩺 **就绪核验与快照恢复**：通过原生状态、Helm 状态、HTTP / TCP 探针核验就绪并支持部署后巡检；保留校验快照供人工预检回滚。
- 🔔 **多渠道通知**：支持 Webhook、企业微信、飞书、钉钉、Discord、Slack 与 Telegram，内置 Jinja 模板与预览。
- ⚙️ **轻量自托管**：单进程 + SQLite，内置中英文、深色模式、单管理员 OIDC、密钥轮换、在线备份与 Prometheus 指标。

## 功能截图

| 追踪器与当前版本 | 执行器与更新策略 |
| :---: | :---: |
| ![查看镜像来源、版本和摘要](docs/images/tracker-list-zh.png) | ![查看服务绑定、更新模式和最近运行状态](docs/images/executor-list-zh.png) |
| **部署计划与审批** | **上游版本历史** |
| ![审批前对比 nginx 镜像变更](docs/images/deployment-approval-zh.png) | ![按项目、渠道和版本类型筛选历史记录](docs/images/release-history-zh.png) |

截图使用示例数据。[查看完整截图册](FEATURES.md) · [了解部署审批](https://dalamudx.github.io/ReleaseTracker/guides/executors/#approval)

## 工作原理

```mermaid
flowchart TD
    A[Git / OCI 镜像 / Helm Chart] --> B[追踪器筛选与摘要校验]
    B --> C[版本历史与通知]
    B --> D[镜像与 Chart：按策略与窗口入队]
    D --> E[写前复核与必要审批]
    E --> F[留存快照并执行更新]
    F --> G[就绪探针 / 巡检与人工回滚]
```

**立即执行**仅跳过本次维护窗口，不改目标，也不绕过审批、并发限制和资源锁。

## 支持范围

| 版本来源 | 追踪与通知 | 可绑定部署目标 |
| --- | :---: | --- |
| GitHub / GitLab / Gitea / Forgejo / Gitee / GitCode / CNB | ✓ | 仅追踪通知 |
| OCI 容器镜像 | ✓ | Docker / Podman、Portainer、Kubernetes |
| Helm Chart | ✓ | Helm Release |

| 平台 | 支持的目标与方式 | 更新与恢复 |
| --- | --- | --- |
| Docker / Podman | 单容器、Compose 分组（本地 Socket、TLS 及经 SSH 管理远程 Compose） | 按配置重建或经 SSH 更新 Compose 文件；支持快照手动恢复 |
| Portainer | Standalone Stack 中绑定的服务 | 经 Portainer API 更新绑定服务；按快照范围恢复 |
| Kubernetes | Deployment、StatefulSet、DaemonSet | 更新镜像与必要拉取策略；按快照恢复绑定镜像或完整 `spec` |
| Helm | 已有的 Helm Release | 校验 Chart 摘要后执行 `helm upgrade`；核验快照对应的修订后执行 `helm rollback` |

- **Webhook 触发**：GitHub、GitLab、Gitea、Forgejo（仅触发版本检查）。
- **通知渠道**：通用 Webhook、企业微信、飞书、钉钉、Discord、Slack、Telegram。

> [!NOTE]
> 更新或健康检查失败不会自动回滚，恢复须由操作员预检后手动触发。快照与恢复边界因平台而异（见[支持范围](https://dalamudx.github.io/ReleaseTracker/reference/support/#runtimes)），不能代替业务数据备份。

## 快速开始

以下示例适用于**全新安装**，服务仅限本机访问。已有实例请参阅[升级步骤](https://dalamudx.github.io/ReleaseTracker/operations/backup-and-upgrade/#upgrade)。

### 1. 启动服务

在空目录中运行以下命令，或改用下面的 Compose 示例。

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
<summary>改用 Docker Compose</summary>

保存为 `compose.yml`，然后在同一目录启动服务：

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
> 只运行一个实例，保留 `migrate-and-serve` 和 `/app/backend/data` 挂载。生产环境请固定镜像版本，远程访问请配置 [HTTPS 反向代理](https://dalamudx.github.io/ReleaseTracker/operations/reverse-proxy/)。

### 2. 首次登录

从启动日志获取最新的初始化码：

```bash
docker logs releasetracker 2>&1 | grep "Setup code:" | tail -1
```

打开 <http://localhost:8000>，输入初始化码并为 `admin` 设置密码，完成后自动登录。初始化码 30 分钟内有效，过期后重启容器获取新码。请限制日志访问。

### 3. 检查第一个项目

在 **追踪器** 中新建项目，添加 GitHub 来源 `cli/cli`，启用 `stable` 渠道并选择 Release。保存后手动检查，即可查看版本和发布说明。

接下来可以[订阅通知](https://dalamudx.github.io/ReleaseTracker/guides/notifications/)。如果还要更新服务，请添加 OCI 镜像或 Helm Chart 来源，[连接运行环境](https://dalamudx.github.io/ReleaseTracker/guides/deployment-environments/)后[绑定执行器](https://dalamudx.github.io/ReleaseTracker/guides/executors/)。

## 文档导航

| 入门 | 使用指南 | 运维管理 |
| --- | --- | --- |
| [安装与首次运行](https://dalamudx.github.io/ReleaseTracker/getting-started/installation/) | [追踪器与版本规则](https://dalamudx.github.io/ReleaseTracker/guides/trackers/) | [备份、升级与恢复](https://dalamudx.github.io/ReleaseTracker/operations/backup-and-upgrade/) |
| [部署环境](https://dalamudx.github.io/ReleaseTracker/guides/deployment-environments/) | [执行器与更新策略](https://dalamudx.github.io/ReleaseTracker/guides/executors/) | [反向代理](https://dalamudx.github.io/ReleaseTracker/operations/reverse-proxy/) |
| [支持矩阵](https://dalamudx.github.io/ReleaseTracker/reference/support/) | [健康检查与回滚](https://dalamudx.github.io/ReleaseTracker/guides/health-and-rollback/) | [管理员与 OIDC](https://dalamudx.github.io/ReleaseTracker/operations/accounts-and-oidc/) |
| [功能截图](FEATURES.md) | [消息通知](https://dalamudx.github.io/ReleaseTracker/guides/notifications/) | [故障排查](https://dalamudx.github.io/ReleaseTracker/reference/troubleshooting/) |

## 架构概览

单个 Go 进程提供 React / TypeScript 前端、API 和后台调度。SQLite 保存配置与运行记录，dbmate 管理数据库迁移。支持单一管理员，不需要额外的数据库或消息队列服务。

## 开发命令

需要 Go 1.26+、Node.js 24、npm、Make 和 `PATH` 中的 `dbmate`。使用 Helm 执行器还需安装 `helm`。

```bash
git clone https://github.com/dalamudx/ReleaseTracker.git
cd ReleaseTracker
make install
make dev
```

前端：<http://localhost:5173> · API：<http://localhost:8000>

首次启动时，在运行 `make dev` 的终端中找到 `Setup code:`，复制其后的初始化码，在前端页面为 `admin` 设置密码。

<details>
<summary>本地调试、测试、构建与数据库迁移</summary>

前端默认等待后端就绪 60 秒，可通过 `DEV_BACKEND_WAIT_TIMEOUT_SECONDS` 调整。只开发界面可运行 `npm --prefix frontend run dev:ui`。开发数据库和 `backups` 目录默认位于 `backend/data`。

```bash
make test
make lint
make build
make migrate
docker build -t releasetracker:local .
```

`make version VERSION=x.y.z` 同步版本元数据，`make help` 列出完整命令。构建镜像时覆盖 `DBMATE_VERSION` 或 `HELM_VERSION` 须同时提供对应的 `*_SHA256_AMD64` 或 `*_SHA256_ARM64`。

发布说明根据上一个版本标签之后的提交标题自动生成。建议使用 `feat:`、`fix:`、`perf:` 等前缀，破坏性变更用 `!` 标记，例如 `feat(api)!:`。合并提交本身不重复列出；Squash 合并时请确认最终提交标题。

拉取标签后，在仓库根目录运行 `node .github/scripts/release-notes.ts vX.Y.Z` 预览目标版本的发布说明。

</details>

<details>
<summary>Wiki 维护与发布</summary>

在 `docs/` 下同步维护中文 `页面名.md` 和英文 `页面名.en.md`，保留已有锚点。新增页面时，在 [导航配置](.github/docs/navigation.ts) 中添加页面路径和中英文标题。

在仓库根目录使用 Node.js 24 构建并校验 Wiki：

```bash
npm ci --prefix .github/docs --ignore-scripts
npm run build --prefix .github/docs
```

[Docs 工作流](.github/workflows/docs.yml) 在文档 PR 中运行校验器测试、构建 VitePress 站点，并检查双语配对、导航、站内链接、图片和历史锚点。合入 `main` 后自动发布到 GitHub Pages。

修改校验器后，运行 `npm test --prefix .github/docs`。应用的构建与发布见 [CI](.github/workflows/ci.yml) 和 [发布工作流](.github/workflows/release.yml)。

</details>

[版本发布](https://github.com/dalamudx/ReleaseTracker/releases) · [反馈问题](https://github.com/dalamudx/ReleaseTracker/issues)

## 特别感谢

[![LINUX.DO](https://img.shields.io/badge/LINUX.DO-Community-blue?style=flat-square)](https://linux.do)

## 许可证

[GPL-3.0](LICENSE)
