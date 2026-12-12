---
title: 凭证与运行时连接
---

# 凭证与运行时连接

凭证保存鉴权材料，运行时连接保存平台地址并引用凭证。只追踪公开版本时两者都可以不配置；执行更新时必须有可用的运行时连接或 SSH 主机连接。

## 来源凭证 {#credentials}

在 **凭证** 中选择对应类型，再在来源或连接中引用。密钥加密存入数据库，备份必须同时保留[数据库与系统密钥](../operations/backup-and-upgrade.md#backup)。

| 用途 | 凭证内容 |
| --- | --- |
| GitHub / GitLab / Gitea | 有目标仓库读取权限的访问令牌 |
| Helm Chart 仓库 | Basic Auth 用户名与密码 |
| 私有 OCI Registry | 用户名和密码 / PAT |
| Docker / Podman | 按需提供 TLS 的 CA、客户端证书与私钥 |
| Kubernetes | 集群外使用 kubeconfig，集群内可用 ServiceAccount |
| Portainer | API 密钥 |
| 主机 SSH | 私钥（可带口令）或密码 |

带凭证的 GitLab、Gitea、Helm 和自定义 Changelog 请求要求 HTTPS，不允许携带凭证跨源跳转或降级到 HTTP。OCI 重定向由[系统设置](../reference/settings.md#global)单独控制。

## Docker / Podman {#containers}

- 本地连接使用 `unix:///var/run/docker.sock`，不是裸路径；Podman 使用实际 Socket 路径并保留 `unix://` 前缀。
- ReleaseTracker 在容器内运行时，需把 Socket 挂载进容器，例如在 Compose 的 `volumes` 中追加 `- /var/run/docker.sock:/var/run/docker.sock`。
- 远程连接使用 `tcp://host:2376` 并启用 TLS 验证；API 版本一般留空。
- **Podman 模式需要原生 `/libpod/` API**。只提供 Docker 兼容接口的 Socket Proxy 请选择 **Docker** 类型；需要 Pod 和原生 Podman 更新、恢复能力时改用原生 Podman service/socket。
- IP 直连必须启用 TLS。服务端证书须由受信任的 CA 签发，且 IP SAN 包含连接 IP。只有域名证书时，改用匹配的域名或补签含该 IP 的证书。
- CA、客户端证书和私钥填写 PEM 内容。双向 TLS 需同时提供客户端证书和私钥。

!!! warning "运行时连接具有高权限"
    Docker Socket 通常等价于宿主机管理权限，只读挂载也不能让 Docker API 变成只读。不要开放未认证的明文 Docker TCP 端口。

## Kubernetes / Helm {#kubernetes}

工作负载和 Helm Release 共用 Kubernetes 连接。限制可访问的命名空间，只授予发现和更新所需的权限。

- 集群内启用 **In-Cluster**，使用 Pod 的 ServiceAccount 和挂载的 CA。
- 集群外选择含 kubeconfig 的凭证，确认上下文。令牌或客户端证书和私钥须内嵌。不能使用外部认证插件、令牌文件、客户端证书路径或跳过 TLS 验证。

同标签换摘要时，工作负载的拉取策略见[镜像选择](executors.md#images)。

## Portainer {#portainer}

填写实例地址（建议 HTTPS），选择 Portainer 凭证，再发现 Endpoint 和 standalone Stack。逐项核对[服务绑定范围](executors.md#bindings)，不能直接选择任意容器。

Portainer 后接 Podman 时，部署与恢复按端点路由、主机、存储目录及 rootless 状态校验兼容端点身份，不使用每次请求都会变化的 Docker 兼容 ID。需允许读取 Endpoint、`/docker/info` 和 `/docker/version`；身份字段缺失或变化仍会阻断。此身份不代表守护进程代次，容器归属、副本和不可变镜像证据仍需完整；仅含旧随机 ID 的 Podman 快照不会自动转换信任，需重新捕获。

## SSH 主机 {#ssh}

用于更新远程主机上由 Compose 文件管理的项目，无需开放 Docker API。

1. 在 **凭证 → SSH 主机连接** 中填写主机、端口、用户名和认证方式（私钥或密码）。
2. 点击 **获取主机公钥**，与主机上的实际指纹核对后 **确认指纹**，再 **测试连接**。之后公钥变化会拒绝连接。
3. 无法直连时，可选择另一个启用了 **允许作为代理** 的 SSH 连接作为跳板（仅一跳）。

远程主机需要可用的 `docker compose`、`docker-compose`、`podman compose` 或 `podman-compose`，并且 SSH 用户能读写项目文件、执行 Compose。项目发现和版本写入方式见[SSH Compose 目标](executors.md#ssh-compose)。

## 验证连接 {#verify}

创建执行器时选择连接并执行目标发现，确认目标名称、命名空间或 Endpoint 后再绑定来源。发现失败时按[连接排障](../reference/troubleshooting.md#connections)处理，不要通过关闭 TLS 验证绕过证书问题。超时与读取重试可通过 API 调整，见[运行时操作策略](../reference/settings.md#operation-policy)。

## 公开镜像仓库只读探针 {#registry-probe}

排查镜像版本抓取慢时，可在源码环境的 `backend/` 目录运行：

```bash
.venv/bin/python scripts/probe_registry_manifest.py \
  --registry registry.example.com --image team/app
```

探针仅匿名读取公开仓库，不请求 Config Blob、不读取数据库或凭证，也不执行部署。JSON 输出按阶段列出请求次数和耗时。默认检查 10 个版本，单次超时 10 秒，总限时 240 秒。若标签列表超时，尚未进入 Manifest 阶段。
