---
title: 追踪器与版本规则
---

# 追踪器与版本规则

追踪器负责发现和筛选版本，不会自行修改服务。只有配置了[执行器](executors.md)后，版本才会用于运行时更新。

## 添加版本来源 {#sources}

在 **追踪器 → 添加** 中设置不可变的追踪器名称，并添加一个或多个来源。界面中的“追踪渠道”指版本来源，不是下文的发布渠道。

| 来源 | 必需信息 | 需要注意 |
| --- | --- | --- |
| GitHub | `owner/repo` | 无凭证先选 REST 优先；GraphQL 优先需要 PAT |
| GitLab | 项目 ID 或 `group/project` | 自托管填写实例 URL |
| Gitea | `owner/repo`、实例 URL | 私有仓库需要令牌 |
| Helm Chart | Chart 名称、仓库 URL | 私有仓库可使用 Basic Auth |
| OCI 镜像 | 镜像名、Registry 地址 | 私有仓库需要匹配的凭证 |

一个追踪器可同时追踪 GitHub Release、OCI 镜像和 Helm Chart。详情页合并展示相同版本，各来源独立筛选。容器执行器和分组服务绑定镜像来源及发布渠道，Helm 执行器绑定 Chart 来源。Git 发行版不能作为部署目标。凭证与 HTTPS 要求见[凭证与运行时连接](runtime-connections.md#credentials)。

## 筛选发布渠道 {#channels}

每个来源可配置 `stable`、`prerelease`、`beta`、`canary` 发布渠道。渠道名称不决定上游发布类型。

| 设置 | 规则 |
| --- | --- |
| 发布类型 | GitHub / GitLab / Gitea 可按 Release 或 Pre-Release 过滤 |
| 包含正则 | 只保留匹配的版本标签；留空不限制 |
| 排除正则 | 在包含规则之后排除匹配标签；排除优先 |

例如只跟踪 `1.2.x` 的三段版本号，可使用 `^v?1\.2\.\d+$`。保存后先手动检查，确认返回的标签符合预期，再将该渠道绑定到执行器。

## 抓取与最新版本 {#fetching}

| 设置 | 如何选择 |
| --- | --- |
| 检查间隔 | 默认 360 分钟；缩短会增加上游请求量 |
| 单次拉取深度 | 默认 10 条；频繁发布的项目可适当增大 |
| 请求超时 | 默认 15 秒；只影响版本抓取，不是运行时更新超时 |
| 版本选择 | 按最高可比较版本选择；Helm 比较 Chart 版本，不是 appVersion |
| Release 回退 | 上游没有返回 Release 时，可回退到原始 Git Tag |

一次检查有来源失败时，只保存观测结果，不发布新部署目标。下次检查全部成功后，只更新该次检查覆盖的来源。

### 通用标签排序

- 标准版本按语义版本号比较；纯整数按数值比较（混有点分版本时不参与竞争）；`build-99`、`build-100` 等同格式标签按数字排序。
- `latest`、`nightly` 等浮动标签须用包含正则精确指定（如 `^nightly$`）。7–64 位含字母十六进制标签（如 `361952a`）默认视为提交哈希不参与排序，需精确指定或提取数字。
- 不可比较的标签仍保留在历史中；时间不参与排序，无法判定升级方向时仍需审批。

复杂标签可在包含正则中提取 `version`（整数或点分数字）和可选 `revision`（整数），支持 `(?<version>...)` 与 `(?P<version>...)`。下例先比构建号、再比修订号并忽略哈希：

```regex
^(?<version>\d+)\.v[\w_]+-(?<revision>\d+)$
```

可在镜像来源的 **排序规则与预览** 中直接用样例验证，无需保存或抓取；若规则排除了全部已有标签，详情页会提示。

### 镜像标签与摘要

同一标签以最近一次有效检查确认的摘要为准；摘要 `A → B → A` 算两次目标变化。最高候选的摘要未确认，或同渠道等价版本指向不同制品时，渠道显示待确认或冲突，不会自动回退到较低版本。

### 镜像时间

详情页按 **推送时间 → 入库时间 → 仓库修改时间** 顺序显示，缺失时显示“未知”（悬停/聚焦可看完整时间及来源）。不读取 Config Blob、构建时间或 OCI 标签，也不拿首次发现时间补缺。

| 仓库 | 时间来源 |
| --- | --- |
| Docker Hub | 公共标签 API `tag_last_pushed`（推送时间，不发凭证） |
| GHCR | GitHub Packages `created_at`（入库时间） |
| Quay / 自托管 Quay | `start_ts`（入库时间）、`last_modified`（修改时间） |
| Harbor | 制品 `push_time`（推送时间） |
| JFrog / 其他 OCI 仓库 | 摘要请求同次响应的 `Last-Modified`（仓库修改时间，无额外请求） |

- **约束与配额**：原生时间须匹配标签和顶层 manifest 摘要；每次扫描最多追加 10 次请求（共用 5 秒预算），查询失败不影响标签与摘要获取；已知日期仅对同一摘要保留，换摘要不继承。
- **凭证边界**：复用拉取凭证并拒绝跨源重定向。GHCR 仅向 `api.github.com` 发送 GitHub 令牌（需 `read:packages`），不发送 OCI Bearer 令牌；自托管 Quay / Harbor 仅向同源认证端点发送凭证。

### 历史保留

各来源按发布渠道独立计配额（如每渠道 20 条），共享记录分别计数、清理时保留并集，历史顺序沿用自定义排序规则。当前目标及未完成部署/恢复所需的记录受额外保护；分页和清理不影响当前标签指向或渠道选择。

## 自定义 Changelog {#changelog}

上游已有 Release Notes 时保留默认设置。只有说明存放在仓库文件中时，才启用自定义 Changelog；追踪器必须包含 GitHub、GitLab 或 Gitea 来源。

| 文件结构 | 路径模板 | 提取方式 |
| --- | --- | --- |
| 单文件记录多个版本 | `CHANGELOG.md` | 匹配版本段落 |
| 每版本一个文件 | `docs/releases/{version}.md` | 整个文件 |
| Kubernetes 风格 | `CHANGELOG/CHANGELOG-{major}.{minor}.md` | 从匹配段落的子标题开始 |

路径支持 `{tag}`、`{version}`、`{major}`、`{minor}`、`{patch}`。读取引用可选默认分支、发布标签或指定分支 / tag / commit。版本标题留空时自动匹配常见格式；匹配失败再指定标题模板。子标题提取需设置前缀，例如 `Changelog since`。

![自定义 Changelog 的来源、路径与提取配置](../images/trackers-changelog.png)

## 仓库 Webhook {#repository-webhooks}

仓库 Webhook 按现有规则安排抓取。请求内容不会直接写入版本或触发部署，抓取后的更新仍遵循执行器策略。

1. 在 **Webhook → 仓库 Webhook** 中选择 Git 来源和平台协议（GitHub、GitLab、Gitea、Forgejo）。
2. 设置 16–512 个字符的验证密钥。GitHub、Gitea 和 Forgejo 使用请求体 HMAC-SHA256 签名。GitLab 推荐使用生成的 Signing Token（`whsec_`），仅旧实例使用 Secret Token。
3. **版本发布** 只刷新 Git 来源。**Actions 运行成功**（含 GitLab 流水线成功）还可刷新 **联动制品来源** 中选定的同一追踪器下的 OCI 镜像和 Helm Chart。
4. 分支和工作流过滤仅用于工作流事件。多个模式用逗号分隔，事件缺少已配置过滤的字段时不匹配。
5. 将接收地址（`{BASE URL}/api/webhooks/repository/{id}`）和密钥填入 Git 平台，确认平台能访问该地址。启用后查看投递记录，核对事件是否匹配。

验证失败的请求会被拒绝。重复投递记入投递记录，不会重复安排抓取。

## 验证结果 {#verify}

手动检查后核对版本标签、来源、发布渠道和发布说明。关闭追踪器会停止定时检查，不会删除配置。结果不符合预期时，按[版本缺失或未更新](../reference/troubleshooting.md#versions)排查；先修正规则，再启用自动执行。
