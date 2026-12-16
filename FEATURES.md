# 功能截图

[返回首页](README.md) · [任务队列](#任务队列) · [English](FEATURES.en.md)

## 登录与账户设置

![登录页面](docs/images/sign-in-zh.png)
![在用户设置中修改头像和邮箱](docs/images/account-settings-zh.png)

## 仪表盘

![仪表盘概览](docs/images/dashboard-overview-zh.png)

「24 小时新增」按版本首次收录时间统计，点击可查看对应的历史记录。发布趋势按实例时区展示近 7 天或 30 天的上游发布数量，缺少发布时间的版本不计入趋势。点击「需要关注」中的项目可进入筛选后的列表；点击最近的部署或恢复记录可查看任务详情。

## 追踪器

![追踪器列表](docs/images/tracker-list-zh.png)
![版本发布说明](docs/images/release-notes-zh.png)

定义版本来源。支持 GitHub、GitLab、Gitea、Forgejo、Gitee、GitCode、CNB、Helm Chart、OCI 容器镜像仓库，通过发布渠道规则区分 Stable、Pre-Release、Beta、Canary。

### 添加或编辑追踪器

![追踪器基本信息与抓取设置](docs/images/tracker-configuration-zh.png)
![容器镜像与 GitHub 发布渠道](docs/images/release-channels-zh.png)
![自定义更新日志来源与提取规则](docs/images/custom-changelog-zh.png)

## 执行器

![执行器列表](docs/images/executor-list-zh.png)
![部署快照与恢复操作](docs/images/snapshot-history-zh.png)

将 OCI 镜像或 Helm Chart 的发布渠道绑定到实际服务。可手动更新，也可选择立即自动更新或等待维护窗口。快照和恢复方式因目标而异。

### 添加或编辑执行器

![选择部署目标](docs/images/executor-target-zh.png)
![绑定服务与发布渠道](docs/images/executor-bindings-zh.png)
![选择更新策略](docs/images/update-policy-zh.png)
![保存前核对执行器设置](docs/images/executor-review-zh.png)

## 任务队列

![部署计划与镜像变更对比](docs/images/deployment-approval-zh.png)

展开待审批任务，核对目标、恢复范围和配置差异。对符合条件的排队任务选择 **立即执行**，仅本次跳过维护窗口，仍需通过必要的审批和部署检查。

**未解决的失败**按已启用的执行器统计。后续部署或恢复成功，或原部署重新核验通过后，告警自动解除。排队、重试、待审批和清除已结束任务不会解除告警。管理员也可展开失败任务，选择 **标记为已解决** 并填写可选备注。此操作保留失败记录，不会重新部署或解除执行阻塞。禁用执行器会隐藏告警，重新启用时若仍未解决则再次显示。

![手动解决失败告警并填写处理备注](docs/images/resolve-failure-zh.png)

## 部署环境

![部署环境列表](docs/images/deployment-environments-zh.png)

接入 Docker、Podman、Portainer、Kubernetes 环境和 SSH 主机。敏感连接信息由凭证模块统一加密管理。

## 版本历史

![版本历史](docs/images/release-history-zh.png)

按追踪器、渠道和版本类型查看上游发布记录。执行器使用当前渠道选中的目标，不会从历史记录中自动挑选版本。

## 凭证管理

![凭证列表](docs/images/credential-list-zh.png)

集中管理 Git 平台 Token、容器镜像仓库账号、部署环境密钥等敏感信息，入库前加密保存。

## 消息通知

![通知渠道](docs/images/notification-channels-zh.png)

支持通用 Webhook、企业微信、飞书、钉钉、Discord、Slack、Telegram，可按事件订阅并使用自定义消息模板；仓库 Webhook 可在发版或构建成功时即时触发版本拉取。

## 系统设置

![系统设置](docs/images/system-settings-zh.png)
![会话密钥与加密密钥轮换](docs/images/security-keys-zh.png)
![OIDC 提供商与管理员绑定](docs/images/oidc-provider-zh.png)

时区、日志级别、历史与快照保留、备份策略、BASE URL、密钥轮换、OIDC 等运行配置，均可在 Web UI 完成；备份页支持在线备份与恢复。
