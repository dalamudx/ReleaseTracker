---
title: 安装与首次运行
---

# 安装与首次运行 {#_1}

首次部署请使用下方的 Docker Compose 或 Docker 命令。已有数据？先看[升级步骤](../operations/backup-and-upgrade.md#upgrade)。

## 部署要求 {#1}

- 官方镜像支持 `linux/amd64`，服务监听端口 `8000`。
- 持久化并保持可写的数据目录 `/app/backend/data`：其中包含数据库、密钥文件和 `backups` 备份目录。
- 只运行一个实例，不要把同一数据目录挂载给多个活动副本。
- 允许实例访问需要追踪的上游服务。
- 镜像以 root 运行，已有数据卷可能属于 root；改为非 root 运行前先备份并迁移卷权限。

::: warning 保留数据和密钥
重建容器时必须复用数据目录。丢失 `system-secrets.json` 会导致已加密的凭证无法解密。
:::

## 启动容器 {#2-docker}

以下示例只监听宿主机回环地址，适合本机访问或同机反向代理。远程访问请先配置 [HTTPS 代理](../operations/reverse-proxy.md)，不要直接开放管理端口。

使用 Docker Compose 时，先将以下配置保存为 `compose.yml`。使用 `docker run` 可跳过此步。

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

::: code-group

```bash [Docker Compose]
mkdir -p ./data
docker compose up -d
```

```bash [Docker run]
mkdir -p ./data
docker run -d \
  --name releasetracker \
  -p 127.0.0.1:8000:8000 \
  -v "$(pwd)/data:/app/backend/data" \
  --restart unless-stopped \
  ghcr.io/dalamudx/releasetracker:latest migrate-and-serve
```

:::

新装或升级时保留 `migrate-and-serve`。镜像默认[入口命令](../operations/backup-and-upgrade.md#entry-commands){#_2}是 `serve`，不会执行迁移。生产环境请将 `latest` 替换为已验证的版本。

## 首次登录 {#3}

1. 从启动日志复制最新的初始化码：

    ```bash
    docker logs releasetracker 2>&1 | grep "Setup code:" | tail -1
    ```

2. 打开 <http://localhost:8000>，输入初始化码，为 `admin` 设置密码（至少 8 个字符，最多 72 字节）。
3. 点击 **完成初始化**，自动进入仪表盘。

![首次设置管理员密码](../images/admin-setup-zh.png)

初始化码仅用于首次设置，30 分钟内有效。初始化前重启服务会生成新码，旧码立即失效。请限制日志访问。已初始化的实例升级后沿用原账户；忘记密码时使用[本地恢复命令](../operations/accounts-and-oidc.md#password-recovery)。

## 第一次版本检查 {#4}

1. 在 **追踪器** 中新建项目，添加一个 GitHub 来源，例如 `cli/cli`。
2. 启用 `stable` 发布渠道，选择 Release，先保留默认抓取设置。
3. 保存并手动检查，确认能看到版本、来源和发布说明。

公开来源可先匿名访问，遇到限流再添加凭证。完整筛选规则见[追踪器与版本规则](../guides/trackers.md)。

## Kubernetes 部署与资源 {#kubernetes-probes}

使用单副本 Deployment（`replicas: 1`），更新策略设为 `Recreate`，避免新旧实例同时访问数据卷。以下为容器资源配置示例：

```yaml
resources:
  requests:
    cpu: 100m
    memory: 256Mi
  limits:
    cpu: "1"
    memory: 512Mi
```

## 全局配置 {#environment}

首次运行可使用默认值。对外提供服务或使用 OIDC 时，在 **系统设置 → 基础运行环境** 填写公开基础 URL（含子路径），并按需配置[可信反向代理](../operations/reverse-proxy.md)。

## 登录与会话安全 {#security}

- 初始化与登录共用限流：每分钟每个客户端地址最多失败 20 次，全局 100 次。达到上限后请稍候再试。
- 浏览器使用 HttpOnly Cookie 和 CSRF 校验；HTTPS 下启用 `Secure` 与 `__Host-` 前缀。

## 下一步 {#10}

- 只追踪版本：[消息通知](../guides/notifications.md)。
- 还要更新服务：[凭证与部署环境](../guides/deployment-environments.md) → [执行器](../guides/executors.md)。
- [数据目录与备份](../operations/backup-and-upgrade.md#backup){#5}。
- [反向代理与子路径](../operations/reverse-proxy.md){#6}。
- [升级实例](../operations/backup-and-upgrade.md#upgrade){#7}。
- [本地开发](https://github.com/dalamudx/ReleaseTracker#开发命令){#8}。
- [部署故障排查](../reference/troubleshooting.md){#9}。
