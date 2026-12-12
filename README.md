<div align="center">

<img src="docs/assets/logo.svg" alt="" width="80" height="80">

# ReleaseTracker

**跨平台容器服务的版本追踪与受控更新。**

统一追踪 Git 发行版、OCI 镜像和 Helm Chart。可只收新版本提醒，也可按策略、审批与维护窗口安全更新 Docker、Podman、Portainer、Kubernetes、Helm 和 SSH Compose 服务。

[![Release](https://img.shields.io/github/v/release/dalamudx/ReleaseTracker?label=release)](https://github.com/dalamudx/ReleaseTracker/releases/latest)
[![CI](https://github.com/dalamudx/ReleaseTracker/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/dalamudx/ReleaseTracker/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-20232A?logo=react)
[![GPL-3.0](https://img.shields.io/badge/license-GPL--3.0-blue)](LICENSE)

[快速开始](#快速开始) · [在线文档](https://dalamudx.github.io/ReleaseTracker/) · [功能截图](FEATURES.md) · [版本发布](https://github.com/dalamudx/ReleaseTracker/releases) · [English](README.en.md)

</div>

![仪表盘：过去七天的发布趋势、各渠道版本统计和最近发布](docs/images/dashboard.png)

## 为什么使用 ReleaseTracker？

| 你想做什么 | ReleaseTracker 的做法 |
| --- | --- |
| 只在新版本发布时收到提醒 | 只配追踪器和通知器即可，无需提供任何服务器或集群访问权限。 |
| 确认 `latest` 等浮动标签有没有新构建 | 对比镜像摘要，标签不变也能识别上游重新推送的镜像。 |
| 补丁自动更新，大版本或异常变更先审核 | 按「仅补丁 / 次版本与补丁 / 不限」控范围；超范围、降级或配置漂移先在任务队列审差异。 |
| 平时按夜间窗口更新，紧急修复提前生效 | 设置按时区生效的维护窗口；急需提前时，对排队任务选择「立即执行」。 |
| 一台面板管多种容器环境，不想暴露 Docker 端口 | 统一支持本地 / TLS Docker 与 Podman、Portainer、K8s / Helm 及远程 SSH Compose（可选跳板机）。 |
| 更新完确认真的可用，出问题能有据恢复 | 后台持久化探针验证就绪并支持部署后巡检；保留带校验的更新前快照，预检差异后人工恢复。 |

## 功能特性

- 🔍 **多源追踪与精准筛选**：聚合 GitHub / GitLab / Gitea（含 Webhook 触发）、OCI 镜像与 Helm Chart；按发布渠道、包含 / 排除正则与自定义排序规则筛选，支持同标签换摘要识别和仓库真实时间戳。
- 🚀 **跨平台编排与调度队列**：覆盖 Docker / Podman（单容器与 Compose 分组）、Portainer Stack、Kubernetes 工作负载、Helm Release 和 SSH Compose；支持手动、立即、维护窗口及队列「立即执行」，持久化队列控制并发与资源互斥。
- 🛡️ **版本策略与写前护栏**：支持按补丁或次版本范围自动更新，降级与无法判断方向的升级一律人工确认；首次纳管、配置漂移或归属冲突时展示配置指纹与差异，批准后再写入。
- 🩺 **就绪核验、巡检与快照恢复**：更新后通过原生状态、Helm 状态、HTTP / TCP 探针持久化观察就绪（含 K8s 拉取宽限期），支持部署后定期只读巡检；保留带 SHA-256 校验的快照用于预检与人工恢复。
- 🔔 **灵活通知与模板定制**：支持通用 Webhook、企业微信、飞书、钉钉、Discord、Slack 和 Telegram；内置 Jinja 模板、文案字典、脱敏预览、SSRF 地址校验与持久化重试。
- ⚙️ **单实例自托管运维**：单 Go 进程 + SQLite 开箱即用；提供中英文界面、深色模式、单管理员 OIDC 绑定、凭证加密与密钥轮换、迁移前 / 定时在线备份与 Prometheus 指标。

## 功能截图

| 追踪器与当前版本 | 执行器与更新策略 |
| :---: | :---: |
| ![查看镜像来源、版本和摘要](docs/images/trackers.png) | ![查看服务绑定、更新模式和最近运行状态](docs/images/executors.png) |
| **部署计划与审批** | **上游版本历史** |
| ![审批前对比 nginx 镜像变更](docs/images/task-approval.png) | ![按项目、渠道和版本类型筛选历史记录](docs/images/history.png) |

截图使用示例数据。[查看完整截图册](FEATURES.md) · [了解部署审批](https://dalamudx.github.io/ReleaseTracker/guides/executors/#approval)

## 工作原理

```mermaid
flowchart TD
    A[Git 发行版] --> C[追踪器：渠道、正则与摘要筛选]
    B[OCI 镜像与 Helm Chart] --> C
    C --> D[版本历史与新版本通知]
    C -->|仅镜像与 Chart| E[按策略与维护窗口入队]
    E --> F[写前复核、防漂移与必要审批]
    F --> G[留存快照并执行跨平台更新]
    G --> H[持久化就绪观察与部署后巡检]
    H --> I[结果通知 / 预检后人工恢复]
```

- **追踪与部署解耦**：只追踪版本或收通知时无需创建执行器，也不用交出运行时权限。
- **队列「立即执行」不破护栏**：仅让原排队任务优先调度并跳过本次维护窗口，不改变部署目标或执行器配置，也不绕过审批、并发限制与资源锁。
- **不自动盲目回滚**：更新或探针失败按执行器策略标记为失败或降级，回滚均由操作员预检差异后手动触发。

## 支持范围

| 版本来源 | 追踪与通知 | 可绑定的部署目标 |
| --- | :---: | --- |
| GitHub、GitLab、Gitea 发行版 | ✓ | 仅追踪与通知，不直接部署 |
| OCI 容器镜像 | ✓ | Docker / Podman 容器与 Compose、Portainer Stack、Kubernetes 工作负载、SSH Compose |
| Helm Chart | ✓ | Helm Release |

| 平台 | 支持的目标 | 更新与恢复方式 |
| --- | --- | --- |
| Docker / Podman | 单容器、Compose 分组服务 | 按检查配置重建；支持快照与手动回滚 |
| Portainer | Standalone Stack 中绑定的服务 | 通过 Portainer API 更新绑定服务；按快照范围恢复 |
| Kubernetes | Deployment、StatefulSet、DaemonSet | 更新容器镜像与必要拉取策略；支持快照或集群修订恢复 |
| Helm | 已有的 Helm Release | 校验 Chart 摘要后执行 `helm upgrade --reuse-values`；`helm rollback` 恢复 |
| SSH | 远程主机上的 Docker / Podman Compose 项目 | 原地更新或独立覆盖文件；支持恢复配置文件 |

- **仓库 Webhook**：GitHub、GitLab、Gitea、Forgejo（版本发布与 Actions 成功事件，仅触发拉取检查）。
- **通知渠道**：通用 Webhook、企业微信、飞书、钉钉、Discord、Slack、Telegram。

> [!NOTE]
> 更新或健康检查失败时不会自动回滚。各平台的快照与恢复边界详见[支持范围](https://dalamudx.github.io/ReleaseTracker/reference/support/#runtimes)，不能代替持久卷与业务数据备份。

## 快速开始

以下示例适用于在 `linux/amd64` 上**全新安装**，仅监听本机。已有实例请先阅读[备份与升级](https://dalamudx.github.io/ReleaseTracker/operations/backup-and-upgrade/#upgrade)或[从 1.1.19 切换到 Go](https://dalamudx.github.io/ReleaseTracker/operations/go-cutover-and-rollback/)。

### 1. 启动服务

在空目录中运行以下命令，或改用下面的 Compose 示例。

`latest` 是发布版，可能不含当前分支的新功能。要试用本分支，请先在源码根目录执行 `docker build -t releasetracker:local .`，再将示例中的镜像名替换为 `releasetracker:local`。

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
> 只运行一个实例，保留 `migrate-and-serve`。重建容器时复用 `/app/backend/data` 的挂载目录，数据库和 `system-secrets.json` 必须一起备份。生产环境请固定镜像版本，远程访问请配置 [HTTPS 反向代理](https://dalamudx.github.io/ReleaseTracker/operations/reverse-proxy/)。

### 2. 首次登录

从首次启动日志获取 `admin` 的一次性密码：

```bash
docker logs releasetracker 2>&1 | grep "one-time bootstrap admin password"
```

打开 <http://localhost:8000>，登录后在 **用户设置 → 安全设置** 中立即修改密码。引导密码只在首次初始化时记录，请限制日志访问。

### 3. 检查第一个项目

在 **追踪器** 中新建项目，添加 GitHub 来源 `cli/cli`，启用 `stable` 渠道并选择 Release。保存后手动检查，即可查看版本和发布说明。

接下来可以[订阅通知](https://dalamudx.github.io/ReleaseTracker/guides/notifications/)。如果还要更新服务，请添加 OCI 镜像或 Helm Chart 来源，[连接运行环境](https://dalamudx.github.io/ReleaseTracker/guides/runtime-connections/)后[绑定执行器](https://dalamudx.github.io/ReleaseTracker/guides/executors/)。

## 文档导航

| 入门 | 使用指南 | 运维管理 |
| --- | --- | --- |
| [安装与首次运行](https://dalamudx.github.io/ReleaseTracker/getting-started/installation/) | [追踪器与版本规则](https://dalamudx.github.io/ReleaseTracker/guides/trackers/) | [备份、升级与恢复](https://dalamudx.github.io/ReleaseTracker/operations/backup-and-upgrade/) |
| [运行时连接](https://dalamudx.github.io/ReleaseTracker/guides/runtime-connections/) | [执行器与更新策略](https://dalamudx.github.io/ReleaseTracker/guides/executors/) | [反向代理](https://dalamudx.github.io/ReleaseTracker/operations/reverse-proxy/) |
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

<details>
<summary>本地调试、测试、构建与数据库迁移</summary>

前端默认等待后端就绪 60 秒，可通过 `DEV_BACKEND_WAIT_TIMEOUT_SECONDS` 调整。只开发界面可运行 `npm --prefix frontend run dev:ui`。开发数据库和 `backups` 目录默认位于 `backend/data`。

```bash
make test
make lint
make build
make dbmate-migrate
```

`make version VERSION=x.y.z` 同步版本元数据，`make help` 列出完整命令。构建镜像时覆盖 `DBMATE_VERSION` 或 `HELM_VERSION` 须同时提供对应的 `*_SHA256_AMD64` 或 `*_SHA256_ARM64`。

</details>

<details>
<summary>文档维护与发布检查</summary>

### 文档维护

同步维护中文 `.md` 和英文 `.en.md`，新增页面同步加入 `mkdocs.yml`。每项事实以一处为准，保留旧页锚点。操作指南只在文字难以说明时配图。

```bash
python -m pip install -r docs-requirements.txt
python -m unittest discover -s scripts/tests -p 'test_check_docs.py'
mkdocs build --strict --site-dir site
python scripts/check_docs.py --site-dir site
```

检查覆盖双语配对、导航、内部链接、图片和旧锚点。产品行为变化时还需核对支持矩阵和操作示例。依赖审计、SBOM 与发布流程见 [CI](.github/workflows/ci.yml) 和 [发布工作流](.github/workflows/release.yml)。

</details>

[版本发布](https://github.com/dalamudx/ReleaseTracker/releases) · [反馈问题](https://github.com/dalamudx/ReleaseTracker/issues)

## 特别感谢

[![LINUX.DO](https://img.shields.io/badge/LINUX.DO-Community-blue)](https://linux.do)

## 许可证

[GPL-3.0](LICENSE)
