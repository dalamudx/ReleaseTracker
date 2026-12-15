# 功能截图 / Feature Screenshots

[返回首页](README.md) · [English README](README.en.md) · [任务队列 / Task queue](#任务队列--task-queue)

## 登录 / Login

![Login](docs/images/sign-in-zh.png)

## 仪表盘 / Dashboard

![Dashboard](docs/images/dashboard-overview-zh.png)

「24 小时新增」按版本首次收录时间统计，点击可查看对应的历史记录。发布趋势按实例时区展示近 7 天或 30 天的上游发布数量，缺少发布时间的版本不计入趋势。点击「需要关注」中的项目可进入筛选后的列表；点击最近的部署或恢复记录可查看任务详情。

“New in 24 hours” counts versions first recorded in the last 24 hours and links to the matching history. The 7- or 30-day trend uses upstream publication dates in the instance time zone and excludes versions without a known publication time. Select an item under “Needs attention” to open the filtered list, or select a recent deployment or recovery to view the task.

## 追踪器 / Trackers

![Trackers](docs/images/tracker-list-zh.png)
![Release Notes](docs/images/release-notes-zh.png)

定义版本来源。支持 GitHub、GitLab、Gitea、Helm Chart、OCI 容器镜像仓库，通过发布渠道规则区分 Stable、Pre-Release、Beta、Canary。

Define release sources. Supports GitHub, GitLab, Gitea, Helm charts, and OCI registries; release channel rules separate Stable, Pre-Release, Beta, and Canary streams.

### 编辑/添加追踪器 / Edit & Add Tracker

![Tracker identity and fetch preferences](docs/images/tracker-configuration-zh.png)
![Container and GitHub release channels](docs/images/release-channels-zh.png)
![Custom changelog source and extraction rules](docs/images/custom-changelog-zh.png)

## 执行器 / Executors

![Executors](docs/images/executor-list-zh.png)
![Deployment snapshots and recovery actions](docs/images/snapshot-history-zh.png)

将 OCI 镜像或 Helm Chart 的发布渠道绑定到实际服务。可手动更新，也可选择立即自动更新或等待维护窗口。快照和恢复方式因目标而异。

Bind an OCI image or Helm chart channel to a service. Update manually, automatically on release, or during a maintenance window. Snapshot and recovery options depend on the target.

### 编辑/添加执行器 / Edit & Add Executor

![Select a runtime target](docs/images/executor-target-zh.png)
![Bind services to release channels](docs/images/executor-bindings-zh.png)
![Choose an update policy](docs/images/update-policy-zh.png)
![Review executor settings before saving](docs/images/executor-review-zh.png)

## 任务队列 / Task queue

![部署计划与镜像变更对比](docs/images/deployment-approval-zh.png)

展开待审批任务，核对目标、恢复范围和配置差异。对符合条件的排队任务选择 **立即执行**，仅本次跳过维护窗口，仍需通过必要的审批和部署检查。

[View the plan in English](docs/images/deployment-approval-en.png). Expand a pending task to review the target, recovery scope and configuration diff. **Run now** prioritizes an eligible queued deployment and skips its maintenance window once. Required approvals and deployment checks still apply.

## 运行时连接 / Runtime Connections

![Runtime Connections](docs/images/runtime-connections-zh.png)

接入 Docker、Podman、Portainer、Kubernetes 环境和 SSH 主机。敏感连接信息由凭证模块统一加密管理。

Connect Docker, Podman, Portainer, Kubernetes environments and SSH hosts. Connection secrets are managed and encrypted through the credentials module.

## 版本历史 / Release History

![Release History](docs/images/release-history-zh.png)

按追踪器、渠道和版本类型查看上游发布记录。执行器使用当前渠道选中的目标，不会从历史记录中自动挑选版本。

Browse past releases by tracker, channel and release type. Executors use the current channel selection, not a version picked from history.


## 凭证管理 / Credentials

![Credentials](docs/images/credential-list-zh.png)

集中管理 Git 平台 Token、容器镜像仓库账号、运行时连接密钥等敏感信息，入库前加密保存。

Central store for Git tokens, container registry credentials, and runtime connection secrets. Sensitive fields are encrypted before persistence.

## 消息通知 / Notifications

![Notifications](docs/images/notification-channels-zh.png)

支持通用 Webhook、企业微信、飞书、钉钉、Discord、Slack、Telegram，可按事件订阅并使用自定义消息模板；仓库 Webhook 可在发版或构建成功时即时触发版本拉取。

Generic Webhook, WeCom, Feishu, DingTalk, Discord, Slack and Telegram notifications with per-event subscriptions and custom message templates; repository webhooks trigger immediate refreshes on releases or successful builds.

## 系统设置 / System Settings

![System Settings](docs/images/system-settings-zh.png)
![Session and encryption key rotation](docs/images/security-keys-zh.png)
![OIDC provider and administrator binding](docs/images/oidc-provider-zh.png)

时区、日志级别、历史与快照保留、备份策略、BASE URL、密钥轮换、OIDC 等运行配置，均可在 Web UI 完成；备份页支持在线备份与恢复。

Time zone, log level, history and snapshot retention, backup policy, BASE URL, key rotation and OIDC are all configurable from the Web UI; the backup page supports online backup and restore.