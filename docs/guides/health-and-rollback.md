---
title: 健康检查与回滚
---

# 健康检查与回滚

更新命令成功不等于应用可用。健康检查用于验证更新结果；回滚是操作员确认后的独立操作，更新或探测失败都不会自动回滚。

## 选择健康检查 {#health-checks}

部署后由后台持久化执行就绪观察，重启后继续。

| 策略 | 适用情况 |
| --- | --- |
| 自动 | 优先使用运行时能力，适合首次配置 |
| 运行时原生 | 容器已有 healthcheck，或 Kubernetes 工作负载的 rollout 状态；没有 healthcheck 时“运行中”不等于业务就绪 |
| Helm 状态 | 核对目标修订、Chart 版本和 `deployed` 状态。业务接口需单独验证 |
| 手动 HTTP | 有明确的公网健康端点，需要检查状态码或响应内容 |
| 手动 TCP | 只需确认端口可连接，不验证应用协议 |
| 关闭 | 在外部自行验证 |

HTTP 探针默认只允许公网地址，端口限 HTTP `80/8080`、HTTPS `443/8443/9443`。仅启用证书校验的 HTTPS 域名可使用[受信任的 fake-IP 网段](../guides/notifications.md#security)。建议指定状态码（如 `200,204`）。留空时接受 200–399，但仍拒绝重定向。

默认观察总期限 600 秒、单次超时 10 秒、间隔 5 秒、稳定期 10 秒，可在执行器中单独覆盖。Kubernetes 观察会跟踪本次目标 Pod：Pod 被替换或重启次数增长会重置稳定计时，读取不到 Pod 时不判定成功。使用 Digest 引用时还会核对各副本实际运行的镜像摘要；Tag 引用无法证明重新推送前后内容相同。

## 失败处理策略 {#failure-policy}

就绪观察遵循执行器的“失败时”设置：

- **标记为失败**：任务失败。
- **标记为降级**：更新保持已应用，任务以“部署已标记为降级”结束，运行记录以 `degraded:` 开头。

两者都不会撤销已完成的更新；目标发生变化或无法观察时转为人工处理。探针失败只记录归类原因（超时、连接被拒绝、状态码不符等），不记录 URL 或响应内容。

## Kubernetes 镜像拉取宽限 {#image-pull}

Deployment 的新 Pod 遇到超时、临时断连或仓库 5xx 等可恢复的拉取错误时，就绪期限到达后进入只读宽限期。每 30–120 秒复检，不重新部署或增加尝试次数，重启不重置期限。期间就绪则原任务成功并保留延迟记录，超时按[失败策略](#failure-policy)处理。镜像不存在、鉴权失败、CrashLoopBackOff 或 OOM 等故障不进入宽限期。

- 宽限期在[全局配置](../reference/settings.md#global)的“镜像拉取宽限期”中调整：默认 1800 秒，范围 0–3600，0 为禁用。保存后新的就绪观察使用新值，已记录的任务沿用其保存时的期限。
- 仅适用于 Deployment，不适用于 StatefulSet、DaemonSet、Helm 或其他运行时。
- 已失败的任务不会自动重放，可在任务页发起只读就绪复检。
- 采用 `Recreate` 策略时镜像不可用会导致服务中断，宽限期不是可用性保证，请配合集群告警。

## 部署后只读巡检 {#runtime-watch}

在[全局配置](../reference/settings.md#global)的“部署后就绪巡检”中设置巡检间隔（300–86400 秒，默认 `0` 关闭）后，系统定期只读检查最近一次成功部署且经过就绪验证的目标，包括已配置的 HTTP/TCP 探针。保存后立即按新间隔启动或停止巡检，重启后沿用保存值。连续三次不健康、目标漂移、无法读取或 Pod 反复重启时，向订阅“任务处理异常”的通知渠道发送一条去重提醒。

每轮最多检查 16 个到期目标，正在更新、等待就绪或需要人工处理的目标会跳过。配置值是最小间隔。巡检不会部署、回滚或改写历史，仍需保留集群和业务监控。

## 快照与保留 {#snapshots}

各目标的[快照和恢复范围](../reference/support.md#runtimes)不同。快照不包含持久卷、业务数据库或数据迁移结果，也不保证还原容器或 Pod ID。

在执行器快照历史中核对时间和镜像。锁定的快照不参与自动清理、不能直接删除；正在用于回滚的快照受保护。保留数量见[系统设置](../reference/settings.md#global)，受保护的快照会使实际数量超过设定值。

快照 API 返回完整性状态：

| 状态 | 含义 |
| --- | --- |
| `verified` | 内容与保存的 SHA-256 和大小一致 |
| `legacy_unverified` | 缺少校验信息，无法确认完整性，不能直接恢复 |
| `invalid` | 校验失败，不能用于恢复 |

单个快照上限 2 MiB。SHA-256 是一致性校验而非签名，不能防御同时修改内容和摘要的数据库写入者。

## 回滚前预检 {#preview}

在执行器的快照历史中选择 **回滚**，对话框会自动预检并显示配置差异。也可用管理员令牌调用 API，`RT_BASE` 需包含部署子路径。

```bash
curl --fail-with-body -X POST \
  "$RT_BASE/api/executors/$EXECUTOR_ID/rollback/preview" \
  -H "Authorization: Bearer $RT_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"snapshot_id": 42, "include_diff": true}'
```

省略 `snapshot_id` 仅在预览时选取最新快照。确认 `snapshot_valid` 为 `true`、`integrity_status` 为 `verified`，且 `configuration_diff` 未截断并含 `review_fingerprint`。失败时查看 `validation_error`。预检不创建任务、不修改运行时，也不保证镜像仍可用。

调用 `POST /api/executors/{id}/rollback` 时，提交明确的 `snapshot_id` 和该快照最新预览返回的 `review_fingerprint`。提交和执行时都会复核。现场变化后，重新预检并确认差异。

## 执行恢复 {#rollback}

1. 暂停可能触发新更新的自动策略，核对实际运行状态。
2. 确认应用支持降级，并备份受影响的应用数据。
3. 核对预检中的恢复范围和差异，输入执行器名称确认回滚。
4. 在任务队列和运行记录中查看结果，独立验证应用健康。

Portainer 副本快照只恢复绑定服务，整栈快照要求当前和快照中的服务均与绑定一致。Kubernetes 工作负载快照可能恢复完整 `spec`，需确认目标 UID 未变、镜像摘要可核验。没有可用快照时，检查集群保留的修订历史。Helm Release 使用 `helm history` 核对修订，再用 `helm rollback` 恢复。

通过 SSH 管理的远程 Compose 目标使用项目恢复流程，见[远程 Compose 目标（SSH）](executors.md#ssh-compose)。实例数据库恢复与执行器回滚不同，见[备份恢复](../operations/backup-and-upgrade.md#restore)。
