---
title: 管理员与 OIDC
---

# 管理员与 OIDC

ReleaseTracker 使用一个稳定的管理员身份，不提供注册、多租户或 RBAC。更改管理员用户名不会转移权限；OIDC 为同一个管理员增加登录方式，不会创建新用户。

首次登录见[安装与首次运行](../getting-started/installation.md)。

## 账户信息 {#profile}

在侧边栏打开用户菜单，选择 **用户设置 → 账户信息**。用户名只读，邮箱可以修改或清空，不改变登录方式或 OIDC 绑定。

选择 **更换头像**，使用不超过 2 MB 的 PNG、JPEG 或 WebP 图片。拖动图片或使用方向键调整位置，滑动缩放条预览裁剪结果。点击 **保存更改** 后生效；选择 **移除头像** 并保存可恢复用户名首字母。

浏览器只上传裁剪后的 128 × 128 像素图片，服务端校验并重新编码为 PNG。头像保存在实例数据库中，随实例备份和恢复，无需额外挂载目录。

## 本地密码恢复 {#password-recovery}

忘记密码或旧默认密码被禁用时，在宿主机上执行：

```bash
docker exec -it releasetracker releasetracker reset-admin-password
```

第一个 `releasetracker` 是容器名，第二个是镜像内的命令。按提示输入两次新密码（至少 8 个字符，最多 72 字节），不要把密码写进命令行。重置会撤销所有现有会话。若尚未初始化，此命令会完成初始化并使初始化码失效。若管理员记录丢失，请从可信备份恢复。

## 绑定 OIDC {#oidc}

1. 配置 [HTTPS 和 BASE URL](reverse-proxy.md)。
2. 在 IdP 注册应用，回调地址填写 `{BASE URL}/auth/oidc/{slug}/callback`，其中 `slug` 与下表一致。
3. 在 **系统设置 → OIDC** 创建提供商，推荐使用 Discovery。
4. 使用本地密码登录，在管理员绑定操作中输入当前本地密码，再跳转到 IdP 完成授权。
5. 返回后确认已绑定，再测试退出后使用 OIDC 登录。保留本地密码作为恢复方式。

| 字段 | 要求 |
| --- | --- |
| Slug | 小写字母、数字和连字符；创建后不可修改 |
| Client ID / Secret | 来自 IdP；编辑时 Secret 留空保留原值 |
| Issuer URL | Discovery 的 HTTPS 地址，必须与签发者一致 |
| 手工端点 | 不使用 Discovery 时配置；授权、Token、JWKS 等端点要求 HTTPS |
| Scopes | 默认 `openid email profile`；必须包含 `openid` |

仅配置提供商不会启用登录。系统只接受一个提供商和一个经过验证的 issuer + subject 绑定，不按邮箱自动匹配用户。修改或删除已绑定的提供商前，先用本地密码确认解绑。

## 登录排障 {#api}

不要公开令牌、客户端密钥或授权回调 URL。

登录失败先检查[OIDC 排障](../reference/troubleshooting.md#oidc)，不要通过关闭签名验证或放宽身份绑定绕过错误。
