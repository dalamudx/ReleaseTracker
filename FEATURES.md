# 功能截图 / Feature Screenshots

[返回首页](README.md) · [English README](README.en.md) · [任务队列 / Task queue](#任务队列--task-queue)

## 登录 / Login

![Login](docs/images/login.png)

## 仪表盘 / Dashboard

![Dashboard](docs/images/dashboard.png)

系统整体状态与近期版本变化概览。

Overview of system state and recent release activity.

## 追踪器 / Trackers

![Trackers](docs/images/trackers.png)
![Release Notes](docs/images/trackers-changelog2.png)

定义版本来源。支持 GitHub、GitLab、Gitea、Helm Chart、OCI 容器镜像仓库，通过发布渠道规则区分 Stable、Pre-Release、Beta、Canary。

Define release sources. Supports GitHub, GitLab, Gitea, Helm charts, and OCI registries; release channel rules separate Stable, Pre-Release, Beta, and Canary streams.

### 编辑/添加追踪器 / Edit & Add Tracker

![Trackers-add](docs/images/trackers-add.png)
![Trackers-add](docs/images/trackers-channels.png)
![Trackers-add](docs/images/trackers-changelog.png)

## 执行器 / Executors

![Executors](docs/images/executors.png)
![Executors](docs/images/executors-snapshot.png)

将 OCI 镜像或 Helm Chart 的发布渠道绑定到实际服务。可手动更新，也可选择立即自动更新或等待维护窗口。快照和恢复方式因目标而异。

Bind an OCI image or Helm chart channel to a service. Update manually, automatically on release, or during a maintenance window. Snapshot and recovery options depend on the target.

### 编辑/添加执行器 / Edit & Add Executor

![Select a runtime target](docs/images/executors-add.png)
![Bind services to release channels](docs/images/executors-binding.png)
![Choose an update policy](docs/images/executors-policy.png)
![Review executor settings before saving](docs/images/executors-confirm.png)

## 任务队列 / Task queue

![部署计划与镜像变更对比](docs/images/task-approval.png)

展开待审批任务，核对目标、恢复范围和配置差异。对符合条件的排队任务选择 **立即执行**，仅本次跳过维护窗口，仍需通过必要的审批和部署检查。

[View the plan in English](docs/images/task-approval.en.png). Expand a pending task to review the target, recovery scope and configuration diff. **Run now** prioritizes an eligible queued deployment and skips its maintenance window once. Required approvals and deployment checks still apply.

## 运行时连接 / Runtime Connections

![Runtime Connections](docs/images/runtime.png)

接入 Docker、Podman、Portainer、Kubernetes 环境和 SSH 主机。敏感连接信息由凭证模块统一加密管理。

Connect Docker, Podman, Portainer, Kubernetes environments and SSH hosts. Connection secrets are managed and encrypted through the credentials module.

## 版本历史 / Release History

![Release History](docs/images/history.png)

按追踪器、渠道和版本类型查看上游发布记录。执行器使用当前渠道选中的目标，不会从历史记录中自动挑选版本。

Browse past releases by tracker, channel and release type. Executors use the current channel selection, not a version picked from history.


## 凭证管理 / Credentials

![Credentials](docs/images/credentials.png)

集中管理 Git 平台 Token、容器镜像仓库账号、运行时连接密钥等敏感信息，入库前加密保存。

Central store for Git tokens, container registry credentials, and runtime connection secrets. Sensitive fields are encrypted before persistence.

## 消息通知 / Notifications

![Notifications](docs/images/notifications.png)

支持通用 Webhook、企业微信、飞书、钉钉、Discord、Slack、Telegram，可按事件订阅并使用自定义消息模板；仓库 Webhook 可在发版或构建成功时即时触发版本拉取。

Generic Webhook, WeCom, Feishu, DingTalk, Discord, Slack and Telegram notifications with per-event subscriptions and custom message templates; repository webhooks trigger immediate refreshes on releases or successful builds.

## 系统设置 / System Settings

![System Settings](docs/images/settings.png)
![System Settings](docs/images/settings-keys.png)
![System Settings](docs/images/settings-oidc.png)

时区、日志级别、历史与快照保留、备份策略、BASE URL、密钥轮换、OIDC 等运行配置，均可在 Web UI 完成；备份页支持在线备份与恢复。

Time zone, log level, history and snapshot retention, backup policy, BASE URL, key rotation and OIDC are all configurable from the Web UI; the backup page supports online backup and restore.