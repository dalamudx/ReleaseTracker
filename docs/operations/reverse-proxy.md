---
title: 反向代理与子路径
---

# 反向代理与子路径

以下 Nginx 示例假设代理与应用在同一宿主机，应用监听 `127.0.0.1:8000`，且证书文件已存在。若代理也在容器内，改用共享网络中的应用服务名，不能使用代理容器自己的回环地址。

在 **系统设置 → 网络配置 → 可信反向代理** 填写应用看到的代理 IP 或 CIDR。应用只信任这些代理转发的客户端地址和协议，用于登录限流和安全 Cookie。多级代理按从右到左的顺序跳过可信节点。

## 根路径部署 {#root}

外部地址为 `https://releases.example.com`，代理保留原请求路径：

```nginx
server {
    listen 443 ssl;
    server_name releases.example.com;
    ssl_certificate /etc/letsencrypt/live/releases.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/releases.example.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8000;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

将 **系统设置 → 基础运行环境 → 公开基础 URL** 设为 `https://releases.example.com`。

## 子路径部署 {#subpath}

外部地址为 `https://example.com/releasetracker`。后端路由仍是 `/api`、`/assets` 等，因此代理需要剥离且只剥离一次 `/releasetracker/` 前缀：

```nginx
server {
    listen 443 ssl;
    server_name example.com;
    ssl_certificate /etc/letsencrypt/live/example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/example.com/privkey.pem;

    location = /releasetracker {
        return 308 /releasetracker/;
    }
    location /releasetracker/ {
        proxy_pass http://127.0.0.1:8000/;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

保留 `proxy_pass` 末尾的 `/`，让 Nginx 用 `/` 替换匹配的前缀。首次通过本机地址登录，将 **公开基础 URL** 设为 `https://example.com/releasetracker`，再从外部地址打开页面。

| 浏览器请求 | 代理发给后端 |
| --- | --- |
| `/releasetracker/` | `/` |
| `/releasetracker/assets/...` | `/assets/...` |
| `/releasetracker/api/...` | `/api/...` |
| `/releasetracker/auth/oidc/provider/callback` | `/auth/oidc/provider/callback` |

公开基础 URL 决定前端基础路径和 OIDC 回调地址。后端路由保持不变，仍需代理剥离前缀。

## 验证 {#verify}

运行 `nginx -t`，通过后重载代理并逐项验证。

1. 首页和直接打开的 `/trackers` 路由均正常（子路径部署加上对应前缀）。
2. 通过外部地址访问 `/api/health/ready`（子路径示例为 `/releasetracker/api/health/ready`），确认返回 JSON。浏览器网络面板中静态资源无 404。
3. 通知链接指向外部地址；启用 OIDC 时，注册的 callback 与 [OIDC 配置](accounts-and-oidc.md#oidc)完全一致。
4. 使用[仓库 Webhook](../guides/trackers.md#repository-webhooks) 时，确认 Git 平台能访问包含子路径的完整接收地址。

本地访问可留空公开基础 URL。对外部署请填写完整的 HTTPS 地址，包含子路径。修改转发头无法纠正地址错误。见[代理排障](../reference/troubleshooting.md#proxy)。
