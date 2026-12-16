---
title: 支持范围
---

# 支持范围

配置步骤见[执行器与更新策略](../guides/executors.md)。

## 部署与账号 {#deployment}

| 项目 | 边界 |
| --- | --- |
| 部署 | 单实例、单调度器；SQLite WAL 不是多副本协调机制 |
| 官方镜像 | `linux/amd64`；容器默认以 root 运行 |
| 管理权限 | 单一管理员，无注册、RBAC 和租户隔离 |
| OIDC | 一个提供商、一个管理员身份绑定 |
| 跨域 | 默认仅允许同源。在全局配置中添加完整的 CORS 来源可开启跨域访问。仍需使用认证和 HTTPS |

## 运行时目标 {#runtimes}

| 目标 | 更新方式 | 更新前快照 | 就绪观察 | 恢复方式 |
| --- | --- | --- | --- | --- |
| Docker / Podman 单容器 | 按检查到的配置重建 | 支持 | 支持 | 快照手动回滚 |
| Docker / Podman Compose 分组 | 重建选定的服务 | 分组配置 | 支持 | 核对项目及成员身份后手动恢复 |
| Portainer standalone Stack | 通过 Portainer API 更新绑定服务 | 副本或整栈配置 | 支持 | 按快照和绑定范围恢复 |
| Kubernetes 工作负载 | 修改容器镜像，必要时更新拉取策略 | 工作负载配置及镜像摘要 | 支持，Deployment 有拉取宽限 | 默认仅恢复绑定容器镜像；可选完整 `spec` |
| Helm Release | `helm upgrade --reuse-values` | 修订标识、Chart 版本、用户 values 与 manifest | Helm 状态 | 核验历史修订后执行 `helm rollback` |
| 远程 Compose（SSH） | 通过 SSH 改写 Compose / 环境 / 覆盖文件后执行 Compose | 项目文件与服务镜像标识 | 支持 | 历史快照可恢复绑定服务；锁定时单独处理文件或核验解锁 |

附加限制：

- Portainer 不支持 Swarm、Kubernetes 或 Git 管理的 Stack。写入整栈配置须覆盖全部服务，单服务替换的条件见[创建与绑定](../guides/executors.md#bindings)。
- Kubernetes 仅支持 Deployment、StatefulSet 和 DaemonSet，不含 Job / CronJob。`Never` 拉取策略的例外按[工作负载执行器](../guides/executors.md#images)设置。
- Helm 3 通过工作负载上的 Helm 标记发现已有 Release。修订校验需要 Secret 存储驱动；已被 Helm 清理的修订不能仅凭快照重建。
- 通过 SSH 更新远程 Compose 要求远程主机有 Docker 或 Podman 的 Compose 工具，镜像表达式复杂或变量共享时拒绝更新。
- 所有目标均不会因更新或健康检查失败自动回滚；恢复不等于还原持久卷或应用数据。

操作要求见[健康检查与回滚](../guides/health-and-rollback.md)。

## 来源与通知 {#sources}

| 项目 | 支持 / 限制 |
| --- | --- |
| 版本来源 | GitHub、GitLab、Gitea、Forgejo、Gitee、GitCode、CNB、Helm Chart、OCI Registry。仅 Helm Chart 和 OCI 镜像来源可绑定执行器 |
| 仓库 Webhook | GitHub、GitLab、Gitea、Forgejo 的版本发布与 Actions 成功事件，只触发拉取 |
| 发布渠道 | `stable`、`prerelease`、`beta`、`canary` |
| 版本筛选 | 包含 / 排除正则匹配标签，不匹配发布正文或作者 |
| 发布时间 | 取决于上游元数据；首次观察时间不能代替真实发布时间 |
| 通知 | 通用 Webhook、企业微信、飞书、钉钉、Discord、Slack、Telegram；不支持自定义请求头、飞书/钉钉加签或最终失败后的手动重放 |

通知与 HTTP 探针的公网地址限制见[通知安全要求](../guides/notifications.md#security)。

## 数据与诊断 {#data}

- **Schema 兼容**：迁移后旧应用版本不一定兼容新 schema，降级须走[备份恢复流程](../operations/backup-and-upgrade.md#restore)。
- **执行历史**：用于运行诊断，不是完整的审计日志。
