# Go 后端升级、交接与回退运维手册（预发布 / RC）

> **当前发布状态**：预发布（RC / HOLD）。在 `docs/operations/go-compatibility-signoff.md` 中列出的阻断项（顶层后台 Worker 守护装配与剩余管理写接口挂载）完成签收前，**禁止**将生产任务队列切换至 Go 镜像，**严禁**同时运行 Python 与 Go 两个实例消费同一生产数据库或队列。

## 1. 镜像与配对恢复点清单

### 1.1 镜像清单（`linux/amd64`）

| 角色 | 镜像标识 / 构建入口 | 关键核验指标 |
|---|---|---|
| 回退基线（Python 1.1.19） | `reg.aoodc.com/dalamudx/releasetracker@sha256:b834576a9c161312cc0d145013e1f1eaf2aa2f94178097583f2225c054dbbe87`（固定摘要，勿用漂移标签） | 本地镜像 ~296.2 MB；26 项既定迁移；需离线保留以便受条件约束的程序回退 |
| 发布候选（纯 Go RC） | `Dockerfile.go`（`linux/amd64` 四阶段构建） | 本地镜像 ~141.9 MB（约 135.3 MiB，缩减 52%）；零 `python`/`pip`/`uv`/`libpython*`/`*.pyc`；内置 `dbmate 2.32.0`、`helm v3.17.3`、CA 证书与 `tzdata`；`HEALTHCHECK ["CMD","/usr/local/bin/releasetracker","healthcheck"]` |

发布候选镜像投产前零 Python 与依赖核验命令：

```bash
# 校验架构与非 Python 健康检查
podman image inspect --format "{{.Architecture}} {{json .Config.Healthcheck}}" <go-rc-image>
# 校验镜像内无 Python 运行时或字节码
podman run --rm --entrypoint /bin/sh <go-rc-image> -c '
  for b in python python3 pip pip3 uv; do ! command -v "$b" >/dev/null 2>&1; done
  test -z "$(find / -xdev \( -name "libpython*" -o -name "*.pyc" \) 2>/dev/null)"
  dbmate --version && helm version --short
'
```

### 1.2 配对恢复点清单

生产切换前**必须**拥有经校验的成对恢复点（单个 ZIP 归档同时锁定数据库快照与密钥材料）：

1. 固定数据目录 `/app/backend/data`（已退役的 `RELEASETRACKER_DB_PATH` 环境变量不得指向其他路径）：
   - `releases.db`（WAL 检查点一致快照）
   - `system-secrets.json`（Fernet 加密密钥链与 JWT 签名密钥材料）
2. 校验成对归档完整性（`manifest.json` 必须包含 `releases.db` 与 `system-secrets.json` 的 SHA-256 及迁移清单）：

```bash
releasetracker inspect-backup /app/backend/data/backups/<archive>.zip
```

## 2. 新装流程（隔离环境 / 全新实例）

1. 准备权限为 `0700` 的持久化数据目录并挂载到容器 `/app/backend/data`：
   ```bash
   mkdir -m 700 -p /srv/releasetracker/data
   podman run -d --name releasetracker \
     -p 127.0.0.1:8000:8000 \
     -v /srv/releasetracker/data:/app/backend/data:Z \
     -e TZ=Asia/Shanghai \
     <go-rc-image> migrate-and-serve
   ```
2. 确认非 Python 健康检查通过并查看初始化日志中的一次性管理员引导密码：
   ```bash
   podman exec releasetracker /usr/local/bin/releasetracker healthcheck
   ```
3. 登录 Web UI 修改管理员密码（或在停机状态下使用 `releasetracker reset-admin-password` 重置）。

## 3. 1.1.19 → Go 升级交接步骤（短维护窗口 + 单消费者）

### 3.1 预检与冻结（不产生停机写冲突）

1. **冻结入口**：通过反向代理屏蔽非管理员写流量及外部 Webhook 派发，暂停新手动部署触发；保留已有队列、回执与通知 Outbox，不删除待处理记录。
2. **排空在途任务与核验**：等待所有 `state = 'running'` 的部署/恢复任务及待就绪观察收敛至终态；记录当前 `queued` / `retry_wait` / `awaiting_approval` / `needs_attention` 数量作为基线。
   - 若存在无法排空的 `running` 写任务（尤其 `mutation_started = true`）或无法确认远端是否已写，**立即推迟切换**。
3. **关系与外键体检**：
   ```bash
   releasetracker audit-database
   ```
   - 必须返回退出码 `0`（零外键违规、零非法父引用）。如检出历史孤儿行，停机后按 `prune-orphans --dry-run` → `--confirm-stopped` 修复并留存安全归档，再复检至退出码 `0`。

### 3.2 单写交接（零双写）

4. **停止旧消费者（1.1.19 Python）**：优雅停止旧容器/Deployment（K3s 场景先 `replicas=0` 并确认 Pod 彻底终止，严禁新旧带 Worker 副本重叠），核验 `tasks` 表中 `state = 'running' AND owner IS NOT NULL` 为 `0`。
5. **成对备份与校验**：
   - 保持 `system.pre_migration_backup = true`（默认开启）。可先显式创建并校验成对归档：
   ```bash
   releasetracker pre-migration-backup
   releasetracker inspect-backup /app/backend/data/backups/<latest>.zip
   ```
6. **迁移与 Go 只读预检**：
   - 执行 `migrate`（内部按顺序处理 `recover-online-restore` → `pre-migration-backup` → `dbmate up`；候选索引 `20261020000001_task_and_admission_indexes.sql` 单独作为可逆迁移交付）。
   - 使用只读预检确认：既有会话有效、所有追踪器与当前选择快照一致、自定义模板与加密凭证可正常解密、历史记录与待审批任务无丢失、公开任务接口不泄漏租约/密钥等私有字段。
7. **开放 Go 服务与观察**：启动 Go 进程，确认 `/api/health/ready` 返回 `200` 且远端无重复变更；如做活体烟测，仅使用隔离测试资源（例如独立 `nginx`/`haproxy` 夹具，绝不改动业务实例）。

## 4. 关键告警与停线条件（Stop-the-Line）

| 指标 / 信号 | 告警 / 停线阈值 | 立即动作 |
|---|---|---|
| 未授权外部写 / 重复部署 | 出现任意 1 次未经审批或重复执行 | **立即停线**：停止 Go Worker 与外部写入，冻结两端并转入路径 B 核对 |
| 密钥 / 快照不可读 | `undecryptable_count > 0` 或启动报密钥/密文错误 | **立即停线**：禁止重启生成新密钥；核对 `system-secrets.json` 配对哈希 |
| 外键 / 业务关系异常 | `audit-database` 返回非零或写路径出现 FK 错误 | **立即停线**：只读冻结，留存不含业务数据的错误计数与审计输出 |
| 渠道选择与基线漂移 | 相同观测下当前可部署版本/摘要与 1.1.19 基线不符 | **立即停线**：停止自动部署，导出诊断快照排查 |
| 队列异常与锁等待 | `needs_attention` 突增、`worker_interrupted` 持续出现、或 SQLite 锁等待持续 > 1s / `/metrics` 抓取 503 | 暂停自动调度与触发，检查是否存在残留旧消费者或磁盘 I/O 争用 |
| 通知重复投递 | 同一事件对同一接收端出现重复发送 | 暂停 Outbox 投递，核对 `release/executor/admission` Outbox 租约状态 |

## 5. 双路径回退 SOP

### 5.1 路径 A：未对外写且向后兼容时的程序回退

**适用前提（必须全部满足）**：
- Go 接管后**未执行任何外部部署/恢复写操作**（`remote_writes == 0`）；
- 未写入 1.1.19 不可读的新格式数据或密文。

**关键实测注意事项（Schema 版本门禁）**：
- 1.1.19 的 `SQLiteStorage.initialize()` 严格校验 `schema_migrations` 为既定 26 项版本集合。如果升级过程已应用 Go 时代追加的可逆索引迁移 `20261020000001_task_and_admission_indexes.sql`（仅创建两个查询索引，不改动任何表或业务数据），直接启动 1.1.19 会 fail-closed 报错 `Database schema is not at the current canonical version`。

**操作步骤**：
1. 优雅停止 Go 实例（`SIGTERM`，确认退出码 `0` 且无残留进程）。
2. 如已应用 `20261020000001`，执行该纯索引迁移的回退（`dbmate down` 或执行其 `-- migrate:down` 段移除 2 个索引并删除 `schema_migrations` 中 `20261020000001` 行）。
3. 用同一份 `/app/backend/data` 卷启动固定摘要的 1.1.19 Python 镜像（`serve`）。
4. 核验 `/api/health/ready == 200`、追踪器/模板/任务可读、凭证解密 `undecryptable_count == 0`。

### 5.2 路径 B：已对外写、兼容性未知或发生异常时的冻结 / 核对 / 离线恢复

**适用前提**：Go 已可能或已确认执行了外部写操作，或无法确认当前库与 1.1.19 完全向后兼容。

> **重要原则**：恢复数据库归档**不会**回滚已经发生变更的远端 Kubernetes / Helm / Portainer / Docker / Podman / SSH 工作负载，也**严禁**为了“恢复成功”而重放历史部署任务。

**操作步骤**：
1. **冻结双端**：停止 Go 与任何 Python 消费者，确认无活跃进程持有数据库或远端写入权限。
2. **离线恢复切换前成对归档**：
   ```bash
   releasetracker restore-backup /path/to/pre-cutover-archive.zip \
     --destination /app/backend/data \
     --confirm-stopped
   ```
   - 恢复过程会自动写入 `restore.review_required` 维护冻结标记，并将归档中所有未终结的旧排队/待审批部署任务标记为 `cancelled`（`approval_pending = 0`）、撤销未投递通知意图，确保**旧授权永不复活**。
3. **核对远端实际状态（需人工确认资源清单）**：
   - 对照切换期间记录的变更日志，逐一检查所有可能受影响的远端资源（K8s Workload 实际镜像与 `pullPolicy`、Helm Release Revision、Portainer Stack Service 声明与容器镜像 ID、Docker/Podman 容器镜像与网络、SSH Compose 远端文件与运行状态）。
   - 记录需人工对齐的资源清单并手动收敛至预期状态。
4. **审阅解锁（仅放行新变更）**：
   ```bash
   releasetracker acknowledge-restore --confirm-reviewed
   ```
   - 解锁后确认旧待审批任务仍保持 `cancelled`，仅允许人工确认后的**新**变更任务正常执行。

## 6. 实测耗时与生产维护窗口估算

基于 6.2 / 6.4 隔离演练（真实 1.1.19 镜像 + Go 二进制，见 `backend-go/compat/cutover_drill.sh` 与 `backend-go/bootstrap/cutover_drill_test.go`）实测数据：

| 阶段 | 隔离演练实测耗时 | 生产维护窗口估算建议 |
|---|---|---|
| `audit-database` + 成对备份归档 + `inspect-backup` | ~38 ms（小库） | 1–3 分钟（视 DB 体积与磁盘吞吐） |
| 排空在途部署 / 就绪观察 | 0–30 s（演练） | 3–10 分钟（按实际业务最慢滚动发布时间预留） |
| `dbmate` 迁移（新增 2 个索引）+ Go 启动就绪 | < 1 s（小库） | 1–2 分钟（含大表建索引余量） |
| 路径 A 兼容程序回退（含索引 down + 1.1.19 启动就绪） | ~6.9 s | 2–5 分钟 |
| 路径 B 离线成对恢复（`restore-backup --confirm-stopped`） | ~19–145 ms（小库） | 5–15 分钟（归档解压校验）+ 远端人工核对时间 |
| **建议标准生产维护窗口** | — | **15–30 分钟**（含预检、单写交接、烟测与路径 A 回退余量） |
