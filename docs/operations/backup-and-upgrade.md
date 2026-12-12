---
title: 备份、升级与密钥
---

# 备份、升级与密钥

以下示例使用[安装指南](../getting-started/installation.md)中的 `releasetracker` 服务和 `./data` 挂载。升级前记录镜像摘要和部署配置。

## 在线备份 {#online-backup}

在 **系统设置 → 实例备份** 创建并下载 ZIP。归档包含 `releases.db`、`system-secrets.json` 和校验清单。密钥轮换期间不能备份。数据库超过 2 GiB 或快照超过 120 秒时，改用[停机备份](#backup)。

!!! warning "备份未加密"
    ZIP 含凭证、会话和密钥。请通过 HTTPS 下载，加密后异机保存。环境变量、外部挂载文件、Kubernetes Secrets 和业务数据需另行备份。

## 保留与清理 {#backup-lifecycle}

归档保存在数据目录下的 `backups/`。在 **系统设置 → 存储与历史保留 → 备份策略** 中设置：

- **保留份数**：默认 7 份。新备份成功后才清理旧归档，跳过正在下载或恢复的文件。手动删除需输入文件名，至少保留一份。
- **自动备份周期**：默认 `0`（关闭）。启用后从最新归档时间起算；无归档或已到期时，在下一次调度检查时备份。超过两个周期未备份会显示过期。

## 在线导入 {#online-import}

在 **实例备份** 选择可信 ZIP，点击 **在线导入**。系统校验文件、数据库、版本和配对密钥后，按原备份时间加入列表。**导入不会替换当前数据。** 若上传失败，请检查反向代理的请求大小限制。

## 在线恢复 {#managed-restore-assessment}

在线恢复默认开启，修改 `system.online_restore` 后需重启。仅使用单实例和支持文件锁的本地文件系统，数据库与密钥不能是符号链接。无法启动时改用[离线恢复](#restore)。

1. 在 **实例备份** 选中归档，点击 **在线恢复**。核对时间、版本和指纹，在 10 分钟内输入完整文件名确认。
2. 如有部署、恢复、下载或待人工处理的任务，先处理再重试。维护期间写请求可能返回 `503`。
3. 系统等待在途操作结束，保存恢复前的安全副本，再替换数据库和密钥。安全副本单独保留至下次恢复。若切换中断，下次启动会先处理未完成的恢复，即使已关闭在线恢复。
4. 用备份中的账号重新登录。核对远端版本、执行器配置和待更新目标后，点击 **复核恢复状态**。此前自动调度和通知暂停；旧会话、待执行任务、审批和待发通知不会恢复。

恢复实例不会回滚业务应用。要撤销部署，请参阅[健康检查与回滚](../guides/health-and-rollback.md)。

## 从自定义数据路径迁移 {#custom-path}

`RELEASETRACKER_DB_PATH` 已停用。容器默认数据目录为 `/app/backend/data`；如设置了 `RELEASETRACKER_DATA_DIR`，服务和维护命令必须使用同一目录。

1. 停止旧实例并备份原目录，保留数据库旁的 `-wal` 文件。关闭所有数据库连接。
2. 将路径替换为原数据库路径，执行 `sqlite3 'file:/path/to/original.db?mode=rw' 'PRAGMA wal_checkpoint(TRUNCATE);'`。仅在命令成功且结果第一列为 `0` 时继续。
3. 将数据库复制到空的数据目录并命名为 `releases.db`，一并复制配对的 `system-secrets.json` 和 `backups/`。核对挂载后移除 `RELEASETRACKER_DB_PATH`，保留原目录以便回退。

## 停机整目录备份 {#backup}

停止实例后再打包整个数据目录。不要在线分别复制数据库和 WAL 文件。

```bash
docker compose stop releasetracker
umask 077
mkdir -p ./backups
tar -czf "./backups/releasetracker-$(date +%Y%m%d-%H%M%S).tar.gz" ./data
```

确认归档包含 `data/releases.db` 和 `data/system-secrets.json`。若只做备份，执行 `docker compose start releasetracker`；准备升级则保持停机。非 Compose 部署使用 `docker stop` 和 `docker start`。

## 升级 {#upgrade}

从 Python 1.1.19 迁移请按[专用升级步骤](go-cutover-and-rollback.md)操作。常规升级前先备份，等待部署和恢复完成。将 `latest` 换成已验证的版本，保留 `migrate-and-serve` 和原数据挂载。

=== "Docker Compose"

    修改 `compose.yml` 中的镜像版本后执行：

    ```bash
    docker compose pull releasetracker
    docker compose stop releasetracker
    docker compose up -d releasetracker
    docker compose logs --tail=100 releasetracker
    ```

=== "Docker run"

    拉取新镜像后重建容器，保留原有的 Socket 挂载、网络和安全参数：

    ```bash
    docker pull ghcr.io/dalamudx/releasetracker:latest
    docker stop releasetracker && docker rm releasetracker
    docker run -d \
      --name releasetracker \
      -p 127.0.0.1:8000:8000 \
      -v "$(pwd)/data:/app/backend/data" \
      --restart unless-stopped \
      ghcr.io/dalamudx/releasetracker:latest migrate-and-serve
    docker logs --tail=100 releasetracker
    ```

启动后登录检查配置、手动版本检查和运行历史。仅 `docker pull` 不会让旧容器切换到新镜像。

## 恢复实例 {#restore}

先停止所有实例，保留当前数据目录。降级时使用升级前的备份和对应镜像，不能只换镜像标签。

**整目录备份**：解压到空目录，检查账号、任务和远端状态后，再用匹配的镜像挂载恢复出的 `data/`。直接还原目录不会自动撤销旧任务。

**ZIP 备份**：使用兼容的 Go 镜像。将可信归档放在 `./backups/BACKUP.zip`。只创建父目录 `./restore`，目标 `new-data` 必须不存在。`--confirm-stopped` 不会替你停止服务。

```bash
mkdir -p ./restore
docker compose run --rm -v "$PWD/backups:/backups:ro" releasetracker \
  inspect-backup /backups/BACKUP.zip
```

校验成功后执行：

```bash
docker compose run --rm -v "$PWD/backups:/backups:ro" -v "$PWD/restore:/restore" \
  releasetracker restore-backup /backups/BACKUP.zip \
  --destination /restore/new-data --confirm-stopped
```

将 `./restore/new-data` 挂载到 `/app/backend/data`，启动服务并按[在线恢复](#managed-restore-assessment)的最后一步复核。也可在停机时对新挂载执行 `docker compose run --rm releasetracker acknowledge-restore --confirm-reviewed`。只在核对远端后解除暂停。

## 轮换密钥 {#keys}

| 密钥 | 操作影响 |
| --- | --- |
| 会话签名密钥 | 现有会话失效，需要重新登录 |
| 数据加密密钥 | 重新加密已存储的加密字段；存在无法解密的数据时拒绝轮换 |

在 **系统设置 → 安全密钥** 操作，前后各保存一份备份。轮换中断时保留原数据和密钥文件并查看日志，不要手工删除密钥字段。

## 镜像入口命令 {#entry-commands}

| 命令 | 用途 |
| --- | --- |
| `migrate-and-serve` | 新装或升级：迁移后启动 |
| `serve` | 镜像默认命令，仅启动，不迁移 |
| `migrate` | 仅迁移，先停止其他实例 |
| `healthcheck` | 检查运行中的服务是否就绪 |
| `import-legacy-settings` | 从旧环境变量一次性导入未保存的策略 |

已有数据库且存在待执行迁移时，默认先备份数据库和密钥，失败则中止迁移。`make dbmate-migrate` 也执行此检查。仅在已有可靠备份时关闭 `system.pre_migration_backup`，下次迁移生效。不要手工改表，详见[迁移排障](../reference/troubleshooting.md#startup)。

**旧策略导入**：停止旧实例，确保新镜像能读取原数据库、密钥和全部旧策略变量，再执行 `docker compose run --rm releasetracker import-legacy-settings`。已保存的值优先。成功后再次执行不会补导遗漏项；核对配置后移除旧变量。

## 清理历史孤儿记录 {#prune-orphans}

常规备份只清理归档副本中的已知孤儿记录，数量见清单 `pruned_orphans`。要修复原库，先预览：

```bash
docker compose run --rm releasetracker prune-orphans --dry-run
```

确认结果，停止所有实例并确保没有密钥轮换，再执行：

```bash
docker compose run --rm releasetracker prune-orphans --confirm-stopped
docker compose run --rm releasetracker audit-database
```

清理前自动保存原始数据库和密钥，遇到未知损坏时回滚。迁移 `20261012000001` 会自行处理已知孤儿记录，无需提前手动清理；其迁移前备份保留原始记录，可能需要离线修复后才能恢复。

## 监控指标 {#metrics}

在 **系统设置 → 网络配置** 生成并保存指标抓取令牌。请求 `GET /metrics` 时发送 `Authorization: Bearer <token>`。撤销令牌并保存后，接口返回 `404`。建议通过内网每 60 秒抓取一次。

```yaml
scrape_configs:
  - job_name: releasetracker
    scrape_interval: 60s
    metrics_path: /metrics
    authorization:
      type: Bearer
      credentials_file: /etc/prometheus/secrets/releasetracker-metrics-token
    static_configs:
      - targets: [releasetracker.infra.svc:8000]
```

指标均为 gauge、带 `releasetracker_` 前缀，标签不含 URL、凭证或 ID，不要对其使用 `rate()`：

| 指标 | 含义 |
| --- | --- |
| `tasks` | 按任务类型/状态统计 |
| `task_oldest_pending_seconds` | 最早排队任务的等待时长 |
| `task_attempts_24h` / `task_attempt_duration_seconds_24h` | 近 24 小时完成次数与耗时总和 |
| `task_errors_24h` | 近 24 小时错误，按有限类别（含 TLS/安全） |
| `fetch_runs_24h` | 近 24 小时来源抓取结果 |
| `notification_outbox` / `notification_oldest_pending_seconds` | 通知队列状态 |
| `backup_last_success_timestamp_seconds` / `backup_failures` | 备份状态（失败计数重启归零） |

告警示例：`releasetracker_tasks{state="needs_attention"} > 0` 或 `releasetracker_notification_oldest_pending_seconds > 600` 持续 5 分钟。队列等待包含维护窗口，长时间排队不一定是故障。
