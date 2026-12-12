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

- 标准版本按版本号比较。纯整数按数值比较，混有点分版本时整数不参与竞争。`build-99` 和 `build-100` 等同格式标签按数字排序。
- `latest`、`nightly` 等浮动标签需用包含正则精确指定，如 `^nightly$`。含字母的 7–64 位十六进制镜像标签（如 `361952a`）可能是提交哈希，默认不参与排序，可精确指定或提取数字。
- 不可比较的标签仍可进入历史。时间不参与排序，无法判断升级级别时仍需复核。

复杂标签可用包含正则提取 `version`（整数或点分数字）和可选的 `revision`（整数）。支持 `(?<version>...)` 和 `(?P<version>...)` 两种写法。以下规则先比较构建号，再比较修订号，忽略哈希。

```regex
^(?<version>\d+)\.v[\w_]+-(?<revision>\d+)$
```

在镜像来源的 **排序规则与预览** 中输入样例即可比较标签，无需保存或抓取。若正则过滤了所有已有标签，详情页会提示。

### 镜像标签与摘要

同一标签以最近一次有效检查确认的摘要为准。摘要从 A 变为 B，再变回 A，算两次目标变化。最高候选的摘要未确认，或同一渠道内等价版本指向不同制品时，渠道显示待确认或冲突，不会自动改选较低版本。

### 镜像时间

详情页依次显示可用的推送时间、入库时间或仓库修改时间，均缺失时显示“未知”。悬停或聚焦可查看完整时间及含义。系统不读取镜像 Config Blob、构建时间或 OCI 标签元数据，也不用发现时间补缺。

| 仓库 | 时间来源 |
| --- | --- |
| Docker Hub | 公共标签 API 的 `tag_last_pushed` 为推送时间，不发送仓库凭证 |
| GHCR | GitHub Packages 的 `created_at` 为包版本入库时间 |
| Quay / 自托管 Quay | `start_ts` 为标签入库时间，`last_modified` 为修改时间 |
| Harbor | 制品的 `push_time` 为推送时间 |
| JFrog / 其他 OCI 仓库 | 从返回摘要的同一次 manifest HEAD/GET 响应读取 `Last-Modified`，仅表示仓库修改时间，无额外请求 |

仓库原生时间须匹配标签和顶层 manifest 摘要。每次扫描最多追加 10 次请求，共用 5 秒预算。查询失败不影响标签和摘要获取，仍可显示 manifest 修改时间。同一摘要可保留已知日期，换摘要后不继承。

时间查询复用来源的拉取凭证，拒绝跨源重定向。GHCR 仅向 `api.github.com` 发送可识别的 GitHub 令牌（需 `read:packages`），不发送交换得到的 OCI Bearer 令牌。自托管 Quay 和 Harbor 分别通过同源 `/v2/auth` 和 `/service/token` 认证挑战识别，凭证只发往同源仓库。

### 历史保留

各来源按发布渠道独立保留历史。每渠道保留 20 条时，共享记录分别计数，清理时保留并集。自定义排序字段也用于历史排序。当前目标及未完成部署或恢复任务所需的记录额外保留。分页和清理不影响当前标签指向或渠道选择。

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
