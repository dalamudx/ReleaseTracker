---
title: ReleaseTracker Wiki
---

# ReleaseTracker

ReleaseTracker 追踪 Git 发行版、容器镜像和 Helm Chart。只想收到新版本提醒？配置追踪器和通知器即可，无需执行器。

## 开始使用 {#_4}

- **首次部署**：[安装、登录并检查第一个项目](getting-started/installation.md)。
- **已有实例**：[备份与升级](operations/backup-and-upgrade.md#upgrade) · [从 1.1.19 切换到 Go](operations/go-cutover-and-rollback.md)。

## 概念关系 {#_1}

| 对象 | 作用 |
| --- | --- |
| 追踪器 | 组织同一个项目的一个或多个版本来源 |
| 版本来源 | 提供版本的 Git 仓库、Helm Chart 或 OCI 镜像仓库 |
| 发布渠道 | 用发布状态和版本规则筛选来源中的版本 |
| 运行时连接 | 访问 Docker、Podman、Portainer、Kubernetes 或 SSH 主机的连接 |
| 执行器 | 将容器镜像或 Helm Chart 的发布渠道绑定到目标，按策略更新 |
| 通知器 | 把版本和执行事件发送到 Webhook、企业微信、飞书、Telegram 等渠道 |

**版本历史**记录上游版本，**执行器快照**用于恢复目标配置，**实例备份**用于恢复 ReleaseTracker 的数据库和密钥。业务数据需另行备份。

## 按任务查阅 {#_2}

| 我想…… | 文档 |
| --- | --- |
| 筛选版本、配置 Changelog 或仓库 Webhook | [追踪器与版本规则](guides/trackers.md) |
| 接入私有来源、容器平台或 SSH 主机 | [凭证与运行时连接](guides/runtime-connections.md) |
| 配置自动更新、维护窗口和部署确认 | [执行器与更新策略](guides/executors.md) |
| 验证更新结果或回滚 | [健康检查与回滚](guides/health-and-rollback.md) |
| 接收版本和执行事件、自定义消息模板 | [消息通知](guides/notifications.md) |
| 配置 HTTPS、子路径或 SSO | [反向代理](operations/reverse-proxy.md) · [管理员与 OIDC](operations/accounts-and-oidc.md) |
| 备份、恢复、升级或轮换密钥 | [备份、升级与密钥](operations/backup-and-upgrade.md) |
| 查参数、支持边界或错误 | [系统设置](reference/settings.md) · [支持范围](reference/support.md) · [故障排查](reference/troubleshooting.md) |

## 使用边界 {#_3}

只运行一个实例。启用自动更新前，先手动核对目标版本和绑定。更新失败不会自动回滚，具体能力见[支持范围](reference/support.md)。
