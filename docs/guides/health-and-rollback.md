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

Deployment 新 Pod 遇到超时、临时断连或仓库 5xx 等可恢复拉取错误时，就绪超时后进入只读宽限期：每 30–120 秒复检，不重新部署或增加尝试次数（重启不重置期限）。期间就绪则任务成功并记录延迟；镜像不存在、鉴权失败、CrashLoopBackOff 或 OOM 不进入宽限期。

- **配置**：在[全局配置](../reference/settings.md#global)调整“镜像拉取宽限期”（默认 1800 秒，范围 0–3600，0 为禁用），仅对新建观察生效。
- **范围与限制**：仅适用于 Deployment（不含 StatefulSet、DaemonSet、Helm 或其他平台）；失败任务不会自动重放，可在任务页只读复检。使用 `Recreate` 策略时宽限期不能避免中断，请配合集群告警。

## 部署后只读巡检 {#runtime-watch}

在[全局配置](../reference/settings.md#global)设置“部署后就绪巡检”（300–86400 秒，默认 `0` 关闭）后，系统定期只读复检最近一次成功部署且通过就绪验证的目标（含已配置的 HTTP/TCP 探针）。连续三次不健康、目标漂移、无法读取或 Pod 反复重启时，向“任务处理异常”通知渠道发送去重告警。

每轮最多检查 16 个到期目标，跳过正在更新、等待就绪或待人工处理的目标；保存后立即生效，不部署、不回滚也不改写历史。

## 快照与保留 {#snapshots}

快照范围[因平台而异](../reference/support.md#runtimes)，不包含持久卷、业务数据库或迁移结果，也不保证还原容器 / Pod ID。锁定的快照和回滚中的快照受保护（实际保留数可能超过[系统设置](../reference/settings.md#global)上限）。

| 完整性状态 | 含义 |
| --- | --- |
| `verified` | 内容与保存的 SHA-256 和大小一致 |
| `legacy_unverified` | 缺少校验信息，不能直接恢复 |
| `invalid` | 校验失败，不可用于恢复 |

单个快照上限 2 MiB；SHA-256 仅用于一致性校验，不是防篡改签名。

## 回滚前预检 {#preview}

在执行器快照历史中点 **回滚** 会自动预检并展示配置差异；也可携带管理员令牌调用 API（`RT_BASE` 须含部署子路径）：

```bash
curl --fail-with-body -X POST \
  "$RT_BASE/api/executors/$EXECUTOR_ID/rollback/preview" \
  -H "Authorization: Bearer $RT_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"snapshot_id": 42, "include_diff": true}'
```

省略 `snapshot_id` 仅在预览时取最新快照。确认 `snapshot_valid: true`、`integrity_status: verified` 且 `configuration_diff` 未截断并含 `review_fingerprint`（失败看 `validation_error`）。预检只读，不保证镜像仍可用。

调用 `POST /api/executors/{id}/rollback` 时必须提交明确的 `snapshot_id` 和最新预览返回的 `review_fingerprint`；提交和执行时均复核，现场变化须重新预检。

## 执行恢复 {#rollback}

1. 暂停可能触发新更新的自动策略，核对现场状态。
2. 确认应用支持降级，并备份业务数据。
3. 核对预检范围与差异，输入执行器名称确认。
4. 查看任务队列结果，并独立验证业务可用性。

各平台差异：Portainer 副本快照仅恢复绑定服务，整栈快照要求现场与快照服务集均匹配绑定；Kubernetes 工作负载快照可能恢复完整 `spec`（须核对 UID 与镜像摘要，无快照时查集群修订历史）；Helm 先用 `helm history` 核对修订再用 `helm rollback`；远程 Compose（SSH）按[项目恢复流程](executors.md#ssh-compose)处理。实例数据库恢复见[备份恢复](../operations/backup-and-upgrade.md#restore)。
