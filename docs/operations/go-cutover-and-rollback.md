---
title: 从 1.1.19 升级到 Go
---

# 从 1.1.19 升级到 Go

仅适用于从 Python 1.1.19 切换到 Go 镜像。新实例请按[安装指南](../getting-started/installation.md)部署，后续版本见[常规升级](backup-and-upgrade.md#upgrade)。

!!! warning "同一时间只运行一个实例"
    先停止旧实例，再启动新实例。即使关闭了外部访问，后台任务仍可能执行。不要让两个版本同时消费同一队列。

## 切换前 {#prepare}

1. 记录旧镜像摘要、部署配置、当前版本和待处理任务。提前拉取并固定已验证的 Go 镜像，保留旧镜像。
2. 检查 Docker / Podman 的 TCP 连接。使用 IP 直连时，服务端证书的 IP SAN 必须包含该地址；否则请改用证书匹配的域名或重签证书。
3. 暂停仓库 Webhook 和手动更新，等待部署、恢复和就绪检查结束。若不能确认远端是否已变更，先核对现场，暂缓升级。
4. 创建并下载[实例备份](backup-and-upgrade.md#online-backup)。停止旧实例，另存[完整数据目录](backup-and-upgrade.md#backup)，确认 `releases.db` 与 `system-secrets.json` 成对可用。**不要重启旧实例。**

## 切换与验证 {#cutover}

以下示例沿用[安装指南](../getting-started/installation.md#2-docker)中的 Compose 服务名。将 `image` 改为已拉取的 Go 镜像，保留原数据挂载和 `command: migrate-and-serve`。

```bash
docker compose run --rm releasetracker audit-database
```

检查失败时不要启动服务。先[排查数据库关系](backup-and-upgrade.md#prune-orphans)。如需导入旧策略变量，在首次启动前执行[一次性导入](backup-and-upgrade.md#entry-commands)。

```bash
docker compose up -d --wait releasetracker
```

等待 `/api/health/ready` 返回 `200`。登录后核对凭证、追踪器选中的版本与摘要、待审批任务和通知记录。确认没有重复部署或重复通知后，再恢复外部入口。

## 何时停止并回退 {#rollback}

发现重复写入、密钥无法解密、数据库校验失败或目标摘要异常时，立即停止 Go 实例并保留现场。**恢复数据库不会撤销远端变更。**

| 情况 | 处理方式 |
| --- | --- |
| 未发生外部写入，且数据库和密钥仍兼容 1.1.19 | 停止 Go 后，可用原镜像启动。若已应用索引迁移 `20261020000001`，1.1.19 会拒绝启动；不要只换镜像或手改迁移记录。 |
| 已迁移、可能写过远端或无法确认兼容性 | 核对实际镜像、Helm 修订或 Compose 配置。用原镜像将切换前的 [ZIP 恢复到新目录](backup-and-upgrade.md#restore)，保留原卷。 |

使用 1.1.19 镜像恢复 ZIP 时，沿用离线恢复示例的挂载和参数，将 `releasetracker restore-backup` 换成 `--entrypoint python releasetracker -m releasetracker.cli restore-backup`。`inspect-backup` 同理。恢复后先核对远端和任务，再解除暂停。需要继续的更新请重新发起，不要重放旧任务。
