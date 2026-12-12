# Go 后端重写 1.1.19 兼容矩阵签收报告（M5 6.6）

- **签收结论**：`RELEASE_READY` — **1.1.19 全部接口、CLI、镜像入口与 10 项后台常驻 Worker 均已完成装配与验证，具备受控单消费者切换条件**（生产操作仍须另行授权，严禁与 Python 1.1.19 并行消费生产队列；实时 DinD/Portainer 特权验收按 `#346` 保留在手动 `runtime-acceptance.yml`）。
- **外键与业务关系检查**：干净（`audit-database` 退出码 0；Go 业务连接逐条启用 `PRAGMA foreign_keys=ON`；历史清理与孤儿修复经 `-race` 与 1.1.19 CLI oracle 验证）。
- **完整机检明细**：`backend-go/compat/inventory/signoff-report.json`（涵盖全部 134 条 HTTP、9 条 CLI、5 条镜像入口命令、10 项后台 Worker、113 处前端调用点）。

## 1. 兼容矩阵汇总

| 维度 | 总数 | 已验证并挂载 (`verified`) | 已批准差异 (`approved_product_diff`) | 控制器已验待挂载 (`controller_ready_unmounted`) | 正式切换阻断 (`cutover_blocker`) |
|---|---:|---:|---:|---:|---:|
| HTTP 路由 | 134 | 126 | 8 | 0 | 0 |
| CLI 命令 | 9 | 9 | 0 | 0 | 0 |
| 镜像入口命令 | 5 | 5 | 0 | 0 | 0 |
| 后台常驻 Workers | 10 | 10 | 0 | 0 | 0 |
| 前端调用点映射 | 113 | 113 | 0 | 0 | 0 |

## 2. 已批准的产品差异（`approved_product_diff`）

- `/docs`、`/redoc`、`/openapi.json`、`/docs/oauth2-redirect`：FastAPI 自动生成的文档路由不作为纯 Go 二进制必需能力；产品 HTTP 契约均由 1.1.19 差分 oracle 与真实前端 Playwright 冒烟验证。

## 3. 全运行时验收矩阵结果

| 运行时 / 能力 | 验收结果 | 证据来源 |
|---|---|---|
| Pure Go 零 Python RC 镜像 (`linux/amd64`) | **PASS**（141.9 MB / -52%） | `bash backend-go/compat/rc-smoke.sh`（零 python/pip/uv/libpython/*.pyc、dbmate 2.32.0、helm v3.17.3、CA/tzdata、Playwright 8 主 SPA 页面 0 错误、SIGTERM=0） |
| Go 全包竞态与单元/集成套件 | **PASS** | `cd backend-go && go test -race -count=1 ./...` 全部包通过；`compat/templates` 与 `compat/differential` 通过 |
| 前端契约、构建与体积预算 | **PASS** | `npm --prefix frontend run lint && test && build && check:bundle`（219.2 KiB gzip）+ 真实前端 8 页 Playwright 冒烟 |
| Kubernetes / K3s Workload | **PASS（隔离与差分）** | `internal/adapter/runtimeprobe` `-race` + M3 K3s 隔离实测与 `compat/deployplan` / `recovery` oracle |
| Helm Release (`helm v3.17.3`) | **PASS（隔离与差分）** | `internal/adapter/helmrelease` `-race` + M3 Helm 隔离实测与 `compat/helmrelease` oracle |
| Docker Engine (Socket / mTLS TCP IP) | **PASS（实时 DinD mTLS）** | `RT_RUN_DOCKER_ACCEPTANCE=1 bash backend-go/compat/run-oracle.sh docker-live-update` 退出码 0（单容器/多网络/静态 IPv4/Compose 双副本更新与恢复）+ `runtimeprobe` `-race` |
| Podman (Native / Pod / Compose + Portainer→Podman) | **PASS（实时 Rootless 5.4.2 + Portainer→Podman）** | `RT_RUN_ROOTLESS_PODMAN_TESTS=1 bash backend-go/compat/runtime/podman_rootless.sh` + `RT_RUN_REAL_PORTAINER_TESTS=1 bash backend-go/compat/run-oracle.sh portainer-podman-identity` 退出码 0 |
| Portainer Stack (CE 2.45.4 + BE 2.45.1) | **PASS（CE 全绑定 + 部分绑定同标签双副本；BE 全绑定/身份/恢复实测通过；换标签受上游 CE/BE API 限制 fail-closed）** | CE: `RT_RUN_REAL_PORTAINER_TESTS=1 RT_STACK_MULTI_REPLICA_PROBE=1 RT_STACK_REPLICA_RESTORE_RECEIPT_FAIL=1` 实测通过；BE 2.45.1 (`edge`/Podman 5.4.2): `TestLivePortainerBEEdgeStackLifecycle` (`-race` 88.97s) 全绿，BE 容器 webhook/recreate 已实测不改 Stack 文件且在 Podman cgroup v2 下报 crun memory swappiness 500 |
| SSH Compose | **PASS（隔离与差分）** | `internal/adapter/sshruntime` `-race` + M3 `compat/ssh` 全套 oracle |
| 6.2/6.3/6.4 交接、5 类故障注入与双路径回退 | **PASS** | `TestM5_62_63_64_CutoverFailureAndRollbackDrills` (`-race`) + `bash backend-go/compat/cutover_drill.sh`（真实 1.1.19 双向验证） |

## 4. 阻断项与生产切换前置核对

- **正式切换阻断项**：`0`（全部 134 条 HTTP、9 条 CLI、5 条镜像命令、10 项后台常驻 Worker、113 处前端调用点均已核验）。
- **生产切换纪律**：生产操作另行授权；切换前必须冻结入口、排空在途变更并停止 Python 1.1.19 旧消费者（严禁双消费者并发），完成配对备份校验后方可启动 Go 容器。
- **已记录例外**：`-race` TSAN shadow memory 与 256MiB `RLIMIT_DATA` 隔离测试分离运行；Portainer 共享 Stack 部分绑定换标签声明变更因上游 CE 2.45.4 与 BE 2.45.1 均无单服务持久改声明 API 保持 fail-closed 拦截；特权 CI 回归入口保留在手动 `workflow_dispatch` 的 `.github/workflows/runtime-acceptance.yml`。

## 5. M0 固定资源性能基线重放对照（1 CPU / 512 MiB 无 Swap，x86_64 cgroup v2）

数据来源：`backend-go/compat/benchmark/sample.json`（Python 1.1.19）与 `backend-go/compat/benchmark/go_sample.json`（纯 Go RC，`bash backend-go/compat/benchmark/go_replay.sh`）：

| 指标 | 1.1.19 Python | 纯 Go RC | 对比变化 |
|---|---:|---:|---|
| 本地镜像体积 (`image_bytes`) | 296,249,612 B (282.5 MiB) | **141,897,282 B (135.3 MiB)** | **-52.1%** |
| 空库启动就绪 (`empty.to_ready_ms`) | 11,236.36 ms | **481.54 ms** | **快 23.3x（-95.7%）** |
| 已有库启动就绪 (`existing.to_ready_ms`) | 8,252.89 ms | **356.61 ms** | **快 23.1x（-95.7%）** |
| 空库静置 RSS (`empty.idle_rss_bytes`) | 109,088,768 B (104.0 MiB) | **36,814,848 B (35.1 MiB)** | **-66.3%** |
| 已有库静置 RSS (`existing.idle_rss_bytes`) | 109,764,608 B (104.7 MiB) | **36,814,848 B (35.1 MiB)** | **-66.5%** |
| 512 任务过滤分页+总数 (`tasks.page_ms` median / max) | 4.152 / 5.837 ms | **1.762 / 3.154 ms** | **快 2.36x（-57.6%）** |
| 真实任务领取 (`tasks.claim_ms` median / max) | 1.905 / 4.348 ms | **4.389 / 6.289 ms** | +2.48 ms（纯 Go `modernc.org/sqlite` 单事务完整租约+作用域+FK 校验，仍在 4.4 ms 低延迟内） |
| 50ms 持锁等待 (`lock.median_wait_ms`) | 54.007 ms | **54.187 ms** | 基本持平（+0.18 ms） |
