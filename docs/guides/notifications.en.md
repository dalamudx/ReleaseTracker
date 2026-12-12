---
title: Notifications
---

# Notifications

Subscribe to release, deployment and system events on the **Notifications** page. Notifications never trigger or block updates. Messages use the time zone in [System settings](../reference/settings.md#global).

## Channel types {#channels}

| Type | Example endpoint | Notes |
| --- | --- | --- |
| Generic Webhook | Any public HTTP(S) URL | JSON with Discord / Slack compatible fields |
| WeCom | `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...` | Markdown message |
| Feishu / Lark | `https://open.feishu.cn/open-apis/bot/v2/hook/...` | Card message colored by event |
| DingTalk | `https://oapi.dingtalk.com/robot/send?access_token=...` | Markdown message |
| Discord | `https://discord.com/api/webhooks/...` | Embed message |
| Slack | `https://hooks.slack.com/services/...` | Text message |
| Telegram | `https://api.telegram.org/bot<token>/sendMessage?chat_id=<chat_id>` | Add `message_thread_id` to post into a topic |

WeCom, Feishu, DingTalk and Telegram responses are also checked for platform errors. Feishu and DingTalk lack signing support here. Use an IP allowlist or include the required keyword in every event’s message. WeCom, Discord and Telegram messages are truncated at about 4096 bytes.

## Configure and test {#setup}

1. Add a channel and set its name, type, endpoint, language and template.
2. Select events and save.
3. Click **Send Test Message** and check the result at the receiver. Verify that failure alerts also arrive before enabling automatic updates.

| Notification event | Sent when |
| --- | --- |
| New release detected | The tracker or a release channel on any source selects a new version |
| Release republished | The selected version stays the same and both digests are known and differ. Editing release notes alone does not qualify. |
| Deployment completed / incomplete / skipped | An executor run ends |
| Readiness check result | Verification ran with notifications enabled. If the channel also subscribes to the corresponding deployment result, that result takes priority. |
| Deployment approval required / Deployment blocked | A deployment plan needs confirmation, or ownership or safety checks block it; see [Deployment plan approval](executors.md#approval) |
| Task processing error | System alerts such as scheduled backup failures and post-deployment watch findings |

Each check combines notifications for the same version. A new stable release still triggers a notification when the tracker’s latest version is a prerelease.

## Message templates {#templates}

Channels default to the **Built-in template**. Create a template or save a copy in **Notification templates**. One title and body cover all events. Jinja conditions, loops and macros are supported. Imports, multiplication and exponentiation are blocked.

- Check `{% if release %}` before reading `version`, `source`, `channel`, `digest`, `notes` or `published_at` from `release`. Image notifications leave `release.published_at` empty.
- Use `{% for service in services %}` to access each service's `name`, `from_display`, `to_display` and `check_label`. When verification data is available, use `health.outcome_label`.
- Under **Translations**, add or override labels with JSON such as `{"zh":{"custom":"提示"},"en":{"custom":"Note"}}`. Reference the label as `{{ labels.custom }}`.
- Choose an event, language, channel format and scenario in **Live Render Preview**. It uses redacted samples without sending a message.

Saving validates every event in both languages. The system adds applicable verification notes and detail links. Unbind all channels before deleting a template.

## Destination security {#security}

- Use public HTTP(S) endpoints on ports `80/8080` for HTTP or `443/8443/9443` for HTTPS. Redirects are blocked.
- Private, loopback, link-local, container-network and cloud metadata addresses are blocked. Trusted fake-IP ranges apply only to HTTPS hostnames. Certificate checks and protected-address restrictions still apply.
- Endpoints are stored in plaintext in SQLite and usually contain tokens. Protect the database and backups; never paste full URLs into public logs or issues.
- Custom HTTP headers are not supported.

## Delivery behavior {#delivery}

The durable queue resumes after restarts. It makes up to four delivery attempts, waiting 30 seconds, 2 minutes and 10 minutes between attempts. Manual replay is unavailable. Delivery discards pending messages if the channel is disabled or no longer subscribes to the event.

Release messages use the current template at delivery. Already rendered deployment and approval messages keep their original content. Local deduplication cannot prevent resends after a crash between delivery and acknowledgment. Make receivers idempotent.

Scheduled backups alert once per failure streak. Success resets the count. Alerts omit paths and keys.

Links depend on [BASE URL](../reference/settings.md#global). If messages do not arrive, see [Notification troubleshooting](../reference/troubleshooting.md#notifications).
