---
title: 消息通知
---

# 消息通知

在 **消息通知** 页面订阅版本、部署和系统事件。通知不触发或阻止更新，消息时间使用[系统设置](../reference/settings.md#global)中的时区。

## 通道类型 {#channels}

| 类型 | 接收地址示例 | 说明 |
| --- | --- | --- |
| 通用 Webhook | 任意公网 HTTP(S) 地址 | JSON 包含 Discord / Slack 兼容字段 |
| 企业微信 | `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...` | Markdown 消息 |
| 飞书 | `https://open.feishu.cn/open-apis/bot/v2/hook/...` | 卡片消息，按事件着色 |
| 钉钉 | `https://oapi.dingtalk.com/robot/send?access_token=...` | Markdown 消息 |
| Discord | `https://discord.com/api/webhooks/...` | Embed 消息 |
| Slack | `https://hooks.slack.com/services/...` | 文本消息 |
| Telegram | `https://api.telegram.org/bot<token>/sendMessage?chat_id=<chat_id>` | 可追加 `message_thread_id` 发送到话题 |

企业微信、飞书、钉钉和 Telegram 还会校验响应中的业务状态。飞书、钉钉不支持加签，可用 IP 白名单或在各事件的模板中写入自定义关键词。企业微信、Discord 和 Telegram 消息约限 4096 字节，超长正文会截断。

## 配置与测试 {#setup}

1. 添加通知渠道，设置名称、类型、接收地址、语言和模板。
2. 选择通知事件并保存。
3. 点击 **发送测试消息**，确认接收方收到消息且格式正确。启用自动更新前，另行验证失败通知能送达。

| 通知事件 | 何时发送 |
| --- | --- |
| 发现新版本 | 追踪器或某个来源的发布渠道选中了新版本 |
| 版本重新发布 | 选中版本不变，前后摘要均已知且不同。仅修改发布说明不会触发 |
| 部署完成 / 部署未完成 / 已跳过部署 | 执行器运行结束 |
| 服务核验结果 | 已开启核验通知且实际执行了核验。同一渠道同时订阅对应部署结果时，优先发送部署结果 |
| 需要确认部署 / 部署已阻断 | 部署计划需要人工确认，或因纳管冲突、安全校验被阻断，见[部署计划确认](executors.md#approval) |
| 任务处理异常 | 定时备份失败、部署后巡检异常等系统告警 |

同次检查中，相同版本的通知会合并。即使追踪器的最新版本是预发布版，稳定渠道选中新版本仍会通知。

## 消息模板 {#templates}

默认使用 **系统内置模板**。可在 **通知模板** 中新建或另存一份，分别编辑标题和正文。所有事件共用一份模板，支持 Jinja 条件、循环和宏，禁止导入、乘法和幂运算。

- 用 `{% if release %}` 判断是否有版本信息。`release` 提供 `version`、`source`、`channel`、`digest`、`notes`、`published_at`。镜像通知的 `release.published_at` 为空。
- 用 `{% for service in services %}` 遍历服务，读取 `name`、`from_display`、`to_display`、`check_label`。有核验结果时可用 `health.outcome_label`。
- 在 **文案字典** 中用 JSON 补充或覆盖词条，例如 `{"zh":{"custom":"提示"},"en":{"custom":"Note"}}`，用 <code v-pre>{{ labels.custom }}</code> 引用。
- 在 **实时渲染预览** 中选择事件、语言、渠道格式和示例场景。预览使用脱敏样例，不发送消息。

保存时校验全部事件的中英文渲染。系统会补充适用的核验说明和详情链接。删除模板前须先解除所有渠道引用。

## 地址和安全要求 {#security}

- 默认仅允许公网 HTTP(S) 地址，HTTP 端口为 `80/8080`，HTTPS 端口为 `443/8443/9443`。不跟随重定向。
- [受信任的 IP 网段](../reference/settings.md#global)仅适用于验证证书的 HTTPS 域名，不能放行回环、链路本地或云元数据等受保护地址。
- 接收地址以明文存储在 SQLite 中，通常包含令牌。保护数据库和备份，不要把完整 URL 贴到公开日志或问题报告。
- 不支持自定义 HTTP 请求头。

## 投递行为 {#delivery}

- **重试与持久化**：队列持久化并在重启后继续，最多投递 4 轮（间隔 30 秒、2 分钟、10 分钟），不支持手动重放；投递时若渠道已停用或取消订阅则丢弃。
- **内容与幂等**：版本通知按投递时的当前模板渲染，部署与审批通知保留原文；发送后确认前崩溃可能重发，接收端应保证幂等。
- **备份告警**：定时备份连续失败只告警一次，成功后重置计数；告警不含路径或密钥。

跳转链接依赖 [BASE URL](../reference/settings.md#global)。收不到消息见[通知排障](../reference/troubleshooting.md#notifications)。
