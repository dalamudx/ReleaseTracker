---
title: 故障排查
---

# 故障排查

先记录发生时间、执行器 / 追踪器名称、运行 ID 和错误类别。分享日志前删除令牌、密码、Webhook URL、kubeconfig 和快照中的敏感字段。

## 登录或密码不可用 {#login}

- 首次登录用 `admin` 和首次启动日志中的引导密码。登录后在 **用户设置 → 安全设置** 修改密码。重启不会重新生成引导密码。
- 忘记密码或旧默认密码已被禁用时，按[管理员恢复步骤](../operations/accounts-and-oidc.md#password-recovery)运行 `releasetracker reset-admin-password`。按提示输入新密码，现有会话将失效。不要删除用户表或密钥文件。
- 登录返回 429 时，按 `Retry-After` 指示的秒数等待。多人同时受限时，核对[可信反向代理](../operations/reverse-proxy.md)。

## OIDC 失败 {#oidc}

- 出现 `redirect_uri_mismatch` 时，逐字核对 IdP 回调与 `{BASE URL}/auth/oidc/{slug}/callback`，包括 HTTPS、子路径和 slug。
- 已配置提供商却无法登录时，确认管理员已完成绑定。
- 绑定或回调失败时，检查 HTTPS、浏览器 Cookie、系统时间和 IdP 签名配置。仅分享错误类别，勿公开完整授权 URL。

修正配置后重新发起完整登录流程，不重放旧回调。见[管理员与 OIDC](../operations/accounts-and-oidc.md#oidc)。

## UI 正常但 API / 资源 404 {#proxy}

核对[反向代理示例](../operations/reverse-proxy.md)。根路径保留原请求路径，子路径只剥离一次前缀。将 **公开基础 URL** 设为完整外部地址，重新加载页面，确认 `/api/health/ready`（含部署前缀）返回 JSON，静态资源无 404。

## 版本缺失或不是预期版本 {#versions}

先手动检查单个来源，核对地址、凭证、上游限流或请求错误，再检查拉取深度、发布渠道和包含／排除规则。规则匹配标签，不匹配正文。

Git 来源检查 Release 与 Tag 回退。镜像来源用 **排序规则与预览** 比较标签，再核对摘要。镜像时间不参与排序。见[版本规则](../guides/trackers.md#channels)。

## 有新版本但未执行更新 {#not-running}

1. 核对执行器绑定的来源、发布渠道和目标摘要。同一标签的摘要可能已变，追踪器显示的最新版本也可能来自其他来源。
2. 核对执行器和运行时的启用状态、手动模式、维护窗口及当前部署版本。
3. 在任务队列和执行历史查看活动任务、待确认计划和跳过原因。见[执行策略](../guides/executors.md#policies)。

## 运行时连接或发现失败 {#connections}

| 目标 | 优先检查 |
| --- | --- |
| Docker / Podman | `unix://` 或 `tcp://` 前缀、Socket 是否挂载、进程权限、服务是否监听 |
| TLS 连接 | 核对证书链、有效期和主机名。Docker / Podman 直连 IP 时，证书的 IP SAN 必须匹配该地址。不要关闭验证 |
| Kubernetes | 当前上下文、凭证有效性、命名空间权限、ServiceAccount |
| Portainer | API 密钥、Endpoint ID、平台可用性与 Stack 类型 |
| SSH | 主机公钥指纹是否变化、认证方式、跳板连接、远端 Compose 工具与文件权限 |

完整配置见[凭证与运行时](../guides/runtime-connections.md)。

## 健康检查失败 {#health}

确认目标支持所选检查，且实例能访问目标。HTTP 探针拒绝私网地址和重定向。HTTPS 域名解析到代理的 fake-IP 池时，核对[受信任的 IP 网段](settings.md#global)。启动慢时调整等待期和探测窗口。TCP 成功仅表示端口可连接。

检查失败不会自动回滚；按[健康检查与回滚](../guides/health-and-rollback.md)决定下一步。

## 更新请求超时 {#update-timeout}

先区分版本抓取、运行时请求和健康探测超时。[运行时操作策略](settings.md#operation-policy)仅限制单次操作。

写请求超时后，服务端可能已接受更新。暂停自动执行，在运行平台核对实际镜像、服务状态和事件，再对照执行历史。不要立即重试。

## 没有快照或快照无效 {#snapshots}

检查目标是否在[支持矩阵](support.md#runtimes)中、是否执行过可捕获快照的更新、快照是否被清理。`legacy_unverified` 不等于损坏；`invalid` 不应继续恢复。使用[预检 API](../guides/health-and-rollback.md#preview)查看原因，不手工修改摘要让快照通过校验。

## 通知未收到 {#notifications}

先测试发送，再核对通知器是否启用、通道与地址是否匹配、事件订阅、目标公网地址和端口，以及接收方的限流、关键词和加签要求。每条通知最多投递 4 次（含首次），失败后不再重放。见[消息通知](../guides/notifications.md)。

## 仓库 Webhook 未触发拉取 {#repository-webhooks}

查看投递记录。无记录时检查公开基础 URL 和 Git 平台到接收地址的连通性。签名失败时核对密钥和认证方式。事件被忽略时检查事件类型、分支和工作流过滤。已触发拉取却无新版本时，检查[来源规则](#versions)。

## 部署等待确认或被阻断 {#approval}

查看任务详情。初次纳管、配置漂移或超出版本限制时，先[核对部署计划](../guides/executors.md#approval)再决定是否确认。目标已归其他实例或执行器管理，或归属标记冲突时，须先解决归属问题。

## 无法启动、写入或迁移 {#startup}

1. 检查日志中的实际错误，确认挂载路径、可写权限、磁盘空间和文件系统限制；不要直接递归放宽全部权限。
2. 确保只有一个活动实例，`releases.db` 与 `system-secrets.json` 来自同一份数据。
3. 迁移失败时，先停服并备份数据库与系统密钥，再对同一数据目录运行 `releasetracker migrate`。该命令会执行待处理的迁移。不要在线手工改表。
4. 若是降级或数据不一致，使用[匹配版本的备份恢复](../operations/backup-and-upgrade.md#restore)。

提交问题时附版本、部署方式、复现步骤和脱敏日志，不附真实数据库、密钥文件或完整快照。
