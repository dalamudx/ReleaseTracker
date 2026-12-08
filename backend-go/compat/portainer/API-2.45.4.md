# Portainer CE / BE 2.45.4：ReleaseTracker 服务级更新方案

**状态：接口分析与实施建议，不是 4.8 的完成证明。** 目标是同一个 Docker Standalone Stack 只绑定 B 时，B 达到批准的不可变镜像目标；A 的声明、容器 ID、镜像 ID、启动时间都不变。声明需要变更时，还要证明下一次正常部署不会将 B 恢复成旧声明。所有运行时操作必须通过 Portainer API。

## 两份文档实际说了什么

核对了官方 [CE 入口](https://api-docs.portainer.io/?edition=ce&version=2.45.4) 和 [BE 入口](https://api-docs.portainer.io/?edition=ee&version=2.45.4) 选择的规范，`info.version` 均为 `2.45.4`，服务器前缀为 `/api`。下表省略此前缀。根索引按精确路径字符串计（不是 HTTP 方法数）：CE 224、BE 379、共有 222。BE 增量包括环境快照、镜像状态、GitOps、策略、可观察性和审计；这不是多了 157 种部署方式。两版均支持 API key 或 JWT，仍受环境及资源权限限制。

| 接口及对象 | CE 2.45.4 | BE 2.45.4 | 对 B-only 更新的意义 |
|---|---|---|---|
| `GET /stacks/{id}`、`GET /stacks/{id}/file` | 当前 Stack 和声明 | 文件还可指定 `version` 或 `commitHash`，两者同传以 commit 为准 | 用来识别现场、比较声明。文件路由只列 GET；未列只保存文件不部署的 PUT/PATCH。 |
| `PUT /stacks/{id}`，文件型 Stack | 请求体公开 `StackFileContent`、`Env`、`Prune`、`RepullImageAndRedeploy` 和弃用的 `PullImage`。文档引用的请求类型名带 Swarm；CE 源码另有 Compose 处理分支。 | 另有 `Registries`、`Webhook` 和 `RollbackTo`（目前仅上一版本）；`Prune` 注明仅适用于 Swarm。 | 两版都没有服务名列表、排除服务、按容器 ID 部署或只保存声明的参数。`Prune` 不是“别重建其他服务”。 |
| `POST /stacks/{id}/git`、`PUT /stacks/{id}/git/redeploy`、Stack webhook | 修改 Git 配置，或拉取并部署 Stack；与提交 Git 文件是不同操作 | 支持额外的 Git 认证类型 / provider；Stack webhook 产品文档另有传 tag、环境变量等示例 | 一个变量只被 B 引用，不能保证部署只触及 B。Git 工作流也不能当作普通文件 Stack 的逐服务提交。 |
| `PUT /endpoints/{id}/forceupdateservice` | `ServiceID`、`PullImage` | 同样的请求字段 | CE 对应代码调用 Docker Swarm `ServiceInspect`、`ServiceUpdate`。这是 Swarm Service，不是 Compose YAML 中一个同名 service，也不写 Stack 文件。 |
| `/endpoints/{id}/docker/...` | 经鉴权的 Docker Engine API 代理 | 同左 | 属于 Portainer API，不需也不应直接连接宿主 socket。适合按原生 ID 核实容器、镜像、标签和副本；引擎容器变了，不代表 Portainer 保存的 Compose 变了。代理不逐条出现在 OpenAPI 索引中。 |
| `POST /docker/{endpoint}/containers/{id}/recreate` | 根规范未列，但 2.45.4 CE 源码注册此路由；载荷只有 `PullImage`，没有目标 tag、digest 或部署标签字段 | 规范同样未列；不能由 CE 源码推定 BE 的许可、权限或行为 | 2.45.1 CE 已做同标签正反实测，B 被重建而 A 与文件不变。两版 2.45.4 仍应分开实测；不能通过对业务容器发一次 POST 来探测能力。 |
| `POST /webhooks/{id}`，资源 webhook | 创建文档只描述 `1=service`；CE 源码对 Service webhook 走 Swarm | 创建/重绑文档另描述 `2=container`，有 `PUT /webhooks/{id}/reassign`。但规范枚举未列 2，执行摘要也只写 service。官方产品手册明确说明 BE 容器 webhook 支持同标签更新和 `?tag=…` | **BE 最有价值的候选。** 可按容器更新，与整栈 webhook 不同。未找到它同时回写 standalone Stack 声明的契约；多副本、容器替换后的归属、是否写回文件均须验证。 |
| 镜像状态、环境快照、历史与恢复 | 可走代理读实际状态；ReleaseTracker 有独立恢复快照 | 另有容器/Swarm 服务 `image_status`、Stack `images_status`、环境快照和历史文件；`RollbackTo` 针对 Stack 文件版本 | 用于诊断或定位差异，不替代实时 inspect、镜像摘要或带指纹的指定快照恢复。不能拿全栈回滚恢复部分绑定。 |

**请求被接受不等于部署成功。** 官方 FAQ 说明 Docker Standalone/Swarm 的整栈创建、更新和 Git redeploy 异步执行；PUT 的 `200` 只是受理。`Status=3` 观察，`1` 再核对实际容器，`2` 已停止，`4` 失败。同栈已有部署可能返回 `409`，先只读复核，不能紧接着重发，更不能把连接中断当作可安全重试。

## 建议：按变更范围选择写法，不按 edition 分叉整个执行器

1. **保留全绑定路径。** 现有提交、恢复前快照和重启观察复用。只有所有可能被整栈写入触及的服务都在本次授权内，才走 Stack PUT。按已验证的服务端版本使用 `RepullImageAndRedeploy`，准备替换弃用字段；这项清理和逐服务能力分别验收。BE 的 registry/webhook 配置做一次更新前后保持不变的对照，不能默认填空或重置。
2. **优先验证部分绑定、声明不变、同标签换 digest。** 使用现有的 endpoint、Stack、项目、服务和实际副本身份，将写入限定到 B 的原生容器。CE 首选验证 recreate；BE 先验证同一能力，再比较容器 webhook。上次正控是人工预置了本地镜像：它证明调用范围，不证明生产任务能够准确选择批准的镜像。必须证明实际拉取或本地已有的镜像与批准 digest 匹配，且容器真正运行该镜像。若请求只能按可变标签解析，需测写前后标签再次漂移；不能以事后发现错误充当写前的镜像授权。必要时评估通过 Portainer 的 Engine 代理按不可变镜像创建 B，但须完整保留配置、网络、卷、归属和快照恢复，不能因 recreate 不合用就静默降级。
3. **部分绑定且必须改声明，先验证 BE，不先改 Portainer。** 在专属 BE Stack 只对 B 触发官方容器 webhook：先检验容器和 A，再用新的读取请求检查 Stack 文件及 `Env` 中 B 的有效镜像引用。若声明也更新，在同一测试 Stack 正常重部署，检查是否仍是新目标。若只更新容器，就记录为“运行时换标签”，不作为 Stack 更新开放。CE 没有查到同等的持久逐服务接口。两个版本均不得用整栈 PUT 补写文件、写私有目录、改用 SSH，或让未绑定服务承担回滚副作用。
4. **明确现有代码需要改变哪里。** `internal/adapter/runtimeprobe/portainer_mutation.go` 的整栈保护保留，不在它上面加例外。`portainer_admission.go` 的证据和 `repository/sqlite/portainer_submit.go` 的写入检查点要区分“目标服务”与“只读基线服务”。目前 `portainer_readiness.go` 要求提交目标数等于整栈服务数；部分绑定应只给 B 授权，用 A 的基线检查隔离，不把 A 填成部署目标。原生 recreate 不能写新的任务标签；必须用可验证的替换容器身份、归属证据和持久回执建立关联，不能删掉原归属检查来让测试通过。多副本逐个替换时记录每个副本的进度，断连只观察、不重发；不能证明发生了什么时进入 `needs_attention`。路径均相对于 `backend-go/`。
5. **BE 不引入默认 webhook 权限。** 应用 API 凭证和可直接触发更新的 webhook URL 分开保管。仅在已有明确授权且实测必要时使用后者，不能将 URL 放进日志、计划摘要或任务结果，不要自动创建或重绑。按实际 endpoint 类型、凭证权限和已验证版本选能力，`403` 不触发更高权限回退。Portainer→Podman 与 Swarm 分开认证，Docker Standalone 的结论不外推。

## 最短验收与决策点

| 场景 | 判定标准 |
|---|---|
| 2.45.4 CE、BE，各建专属文件型 Stack，A/B 共用可变标签，只有 B 绑定 | 正常更新及同标签换摘要分别验证。在动作前后独立核对 A 的有效配置、容器 ID、镜像 ID、启动时间，以及 B 各副本实际镜像。确认没有第二条整栈写请求。 |
| BE webhook 把 B 从旧 tag 改到新 tag | 读取 B 的容器、存储的 Compose 和 Env；重部署后的 B 仍是新目标。只有容器变化不能通过。未获许可的 BE 环境明确记作未测。 |
| 改绑、同标签再次漂移、两副本中途失败、写请求确认丢失 | 旧审批不能作用于新绑定；不能写未经批准的镜像或重发不确定请求；重开数据库能恢复核验。恢复也只允许触及 B。 |
| 整栈、Git、异步和既有回归 | 全绑定流程不退化；`409` 和 `200` 不误判成功；部分绑定永不走全栈 PUT。定向实机通过后再跑一次全量回归，不反复跑无关用例。 |

**决策门槛：** 先做同标签与 BE 换标签这两项隔离试验，再决定哪些写入方式接入持久队列。若两版均没有办法在保持 A 不变时持久修改 B 的声明，再考虑上游提供带服务选择和声明版本前置条件的 API，或由管理员明确选择独立 Stack；拆栈不是现有共享 Stack 的验收结果。此前拒绝有风险的写入是保护，不是 4.8 已完成。

### 证据入口

- 根规范及模块：[CE 根](https://api-docs.portainer.io/versions/ce/2.45.4/openapi.yaml) · [BE 根](https://api-docs.portainer.io/versions/ee/2.45.4/openapi.yaml) · [CE Stack](https://api-docs.portainer.io/versions/ce/2.45.4/stacks.yaml) · [BE Stack](https://api-docs.portainer.io/versions/ee/2.45.4/stacks.yaml) · [CE webhooks](https://api-docs.portainer.io/versions/ce/2.45.4/webhooks.yaml) · [BE webhooks](https://api-docs.portainer.io/versions/ee/2.45.4/webhooks.yaml)。同目录的 `docker.yaml` 和 `endpoints.yaml` 分别定义原生辅助路由和 force-update 等接口。
- CE 2.45.4 源码：[recreate](https://github.com/portainer/portainer/blob/2.45.4/api/http/handler/docker/containers/recreate.go) · [Swarm force-update](https://github.com/portainer/portainer/blob/2.45.4/api/http/handler/endpoints/endpoint_force_update_service.go) · [Stack 更新](https://github.com/portainer/portainer/blob/2.45.4/api/http/handler/stacks/stack_update.go)。
- 产品文档：[BE 容器 webhook](https://docs.portainer.io/user/docker/containers/webhooks) · [Stack webhook](https://docs.portainer.io/user/docker/stacks/webhooks) · [异步部署与 409](https://docs.portainer.io/faqs/troubleshooting/stacks-deployments-and-updates/why-did-my-api-client-start-getting-409-errors-after-upgrading)。产品手册不是对应版本的实机结果。
- CE 2.45.1 的实测见 [README](README.md)，提交 `7d9acda7`。BE 2.45.4 尚未实测：这次没有提供可用于专属环境的 BE 许可。没有更改生产写入路径。

### CE 2.45.4 隔离验证结果

用 `RT_RUN_REAL_PORTAINER_TESTS=1 RT_STACK_CE_2454_PROBE=1 backend/.venv/bin/python backend-go/compat/portainer/isolated.py` 可复跑。测试固定 CE 镜像摘要，并要求 `/api/status` 返回 `2.45.4`。

- A、B 声明同一个标签。只调用 B 的 `recreate`，标签稳定时 B 实际运行的镜像 ID 与指定仓库摘要对应的原生镜像 ID 相同。再在最后一次读取后把本地标签移回旧镜像，仍然只替换 B，但 B 运行的是旧镜像。两次 A 的容器、镜像、启动时间和 Stack 文件都没有变化。这是受控的标签变更，不是生产事故；证明裸 `recreate` 能限制容器范围，不能把写入绑定到审批摘要。
- 在同一版本再次验证，仅修改 B 声明、关闭强制重部署的 Stack PUT 仍不能保证 A 不变。未移动 A 的本地标签时它保持不变；移动后其容器、镜像和启动时间全部变化。保留部分绑定的整栈写入拦截。
- 用经鉴权的 Portainer Engine 代理创建并启动**独立**候选容器，创建请求使用 `repo@sha256:…` 而不是已移回旧镜像的标签。独立 Docker inspect 确认候选容器正在运行指定摘要对应的镜像；A、B 的原生身份及 Stack 文件都未变。这不是 B 的替换、配置保真、接管或恢复证明。

### CE 2.45.4：单副本实际替换与恢复

使用 `RT_RUN_REAL_PORTAINER_TESTS=1 RT_STACK_REPLICA_PROBE=1 backend/.venv/bin/python backend-go/compat/portainer/isolated.py`。专属 Stack 的 `worker`（A）与 `api`（B）共用标签，B 有非默认环境变量、可写命名卷及额外的网络别名。正常部署只用于创建测试 Stack；随后的两次替换都通过 Portainer 的 Engine 代理，未调用 Stack PUT 或 SSH。

- 更新以新仓库摘要创建停止状态的候选，先核对镜像、服务和副本标签、命令、环境、挂载与网络。确认旧 B 已停止后才启动候选。恢复时重新读取磁盘上保存的旧 B 创建配置和镜像摘要，而不是重新启动旧容器。
- 独立 `docker inspect` 和 Stack 的容器列表确认两次替换选中的均是 `api` 的第一个副本，分别运行新、旧镜像 ID。`worker` 通过原 DNS 别名解析到当前 B；同一命名卷中的启动记录由 1 行增长至 2、3 行。每次操作后核对了 A 的容器 ID、镜像、启动时间、配置、挂载和网络，以及 Stack 保存的 Compose 原文。
- **边界：** 这证明该固定配置的单副本在运行时可以安全限定替换范围，不证明任意 Compose 配置都能无损重建，也没有改变 Stack 的标签声明。测试快照不是现有管理页或队列的恢复授权。现有 `portainer_inventory.go` 要求容器的 `Config.Image` 和 Compose 声明逐字相等；本例容器使用摘要而声明仍是标签，不能用原整栈观察器直接结算。下一步需将明确的副本身份、声明、批准摘要和 A 的基线绑定到持久回执，验证重启及写入确认丢失时不会再次替换。

### CE 2.45.4：队列审批与重启后的只读核对

同一隔离夹具中，Go 手动入队、管理员批准后，`PrepareDeploymentRun` 在数据库记录 B 的副本编号、旧容器和镜像 ID、Stack 声明标签、获批的仓库摘要，以及 Stack 原文、环境和未绑定服务现场的 HMAC。此时 `mutation_started=false`，这份记录不是提交回执。仅在已核实的同标签、单绑定单副本 Docker 场景生成该记录；整栈写入限制不变。

测试写入器通过 Portainer API 替换 B 后，新 Go 测试进程打开该数据库副本，以创建请求返回的新容器 ID 读取现场。只有实际镜像 ID、仓库摘要、任务归属、服务/副本身份、Stack 和未绑定服务对照均匹配时才返回该容器的原生状态。更换摘要、声明、引擎、归属、对照哈希或使用旧容器 ID 均未通过。独立 Docker 检查和恢复仍通过。此路径不创建提交回执、不结算部署；下一步是接 Go 写入检查点、保存实际返回的候选容器 ID，并验证确认丢失不重发。

### CE 2.45.4：Go 队列发送绑定副本更新

同一夹具现在由 Go 通过 Portainer 的 Engine 代理创建候选。发送请求前，队列原子保存加密快照和写入标记；取得创建响应后，在停止旧 B 前保存候选的原生 ID。旧 B 仍运行时先比较候选配置、挂载、网络别名和不可变镜像。重开数据库后，只读观察器按保存的 ID、任务归属和摘要核验 B，并检查 A 未变，才将任务结算为 `succeeded`，尝试次数为 1。独立 Docker 检查核实命名卷、网络、镜像、A 的配置和启动时间；Stack 原文未改。

增加 `RT_STACK_REPLICA_LOST_ACK=1` 可验证：Portainer 实际完成创建后由本机测试代理丢弃响应。只出现一个未启动的候选，原 A/B 均未变；没有猜测候选 ID，没有第二次创建，没有移交就绪核验；任务保留快照并进入 `needs_attention`。本节验证的是部署回执；服务级快照不能执行整栈恢复。服务级恢复队列的结果见下节。未覆盖换标签、多副本或 BE webhook。

### CE 2.45.4：管理员确认并恢复绑定副本

`RT_STACK_REPLICA_PROBE=1` 现在从管理员恢复接口确认选定的更新前快照，再由新进程领取任务。指纹绑定当前副本、现场配置和未绑定服务；改绑到 `worker` 后用旧指纹返回 `409`，没有恢复任务。绑定正确时重复确认仅创建一条任务。Go 用快照的旧镜像 ID 核实对应的本地仓库摘要，创建候选并在停止旧 B **之前**将返回的 ID 写入该恢复任务。独立 Docker inspect 按数据库中的 ID 核实了恢复的原镜像、环境、挂载、DNS 和归属标签；A 与 Stack 原文未变。

现场修改 B 的重启策略后，镜像差异预览不提供确认指纹，旧确认返回 `409`；恢复原策略后原任务才可继续。这避免仅展示镜像差异的预览覆盖未显示的现场配置。
增加 `RT_STACK_REPLICA_RESTORE_RECEIPT_FAIL=1` 可在创建候选后使 SQLite 拒绝保存回执。此时原 B 继续运行，A 未变；候选保持未启动，任务进入 `needs_attention`，不自动重试。该结果只覆盖单绑定、单副本、同声明标签的更新前快照，不代表换标签、多副本或 BE 已验收。

### CE 2.45.4：两个绑定副本与第二次创建回执失败

在 `isolated.py` 设置 `RT_STACK_MULTI_REPLICA_PROBE=1`。独立数据库的管理员审批和重新领取验证了 `api` 的两个副本：按 Compose 编号保存原容器 ID 和原镜像 ID，共享已批准的目标摘要。单回执提交入口拒绝这项多副本授权，不登记开始修改。

在同一专属 Stack 上，适配器测试通过 Portainer API 顺序更新两个副本；Docker 独立 inspect 按返回的 ID 核实两个容器都运行指定镜像，服务名、编号和名称保持正确。增加 `RT_STACK_MULTI_RECEIPT_FAIL=1` 后，第二次创建回执被测试回调拒绝：第一个副本保持已更新，第二个原容器完全未变，候选保持未启动。两组场景中未绑定的 `worker` 完整 inspect 和 Stack 保存的原文均不变。此处的创建回执由测试回调处理，不证明多副本队列已提交或结算。

重新启动独立 Go 读取进程后，按两份创建回执的顺序重新核实容器 ID、Compose 编号、运行镜像、任务标签、未绑定服务指纹及保存的 Stack 声明。交换两个有效 ID 不能通过；第二份回执缺失时不发现或补认候选。这是运行时读取验收，尚未把多副本回执保存进部署任务。单副本队列更新、重启结算及管理员快照恢复同时通过实机回归。

### CE 2.45.4：双副本持久队列、重启与部分失败

`RT_STACK_MULTI_REPLICA_PROBE=1` 现在实际从管理员审批的持久任务提交，不再由适配器测试替代队列写入。每个副本创建后、停止原容器前按编号保存返回的容器 ID；下一副本开始前再次复核租约、当前绑定和上一份回执。重开数据库后核验两份回执并结算 `succeeded:1:healthy`。用只读 SQLite 连接取回两个 ID，独立 Docker inspect 均核对到指定镜像和原服务编号。

`RT_STACK_MULTI_RECEIPT_FAIL=1` 使 SQLite 拒写第二份真实创建回执。重启恢复后任务为 `needs_attention`，尝试数和持久回执数均为 1，不能再次领取部署。第一个副本保持目标镜像，第二个原容器整个 inspect 未变，候选未启动；两次实测都没有改变未绑定服务或 Stack 原文。这一验收不代表部分失败后可以自动回滚。

### CE 2.45.4：仅修改运行时标签不能持久升级

`RT_STACK_CE_2454_PROBE=1` 在独立文件型 Stack 上先经 Portainer Engine API 把 `api` 换成**新标签**，保留 Compose 项目、服务、编号和网络别名，确认它运行新镜像 ID、`worker` 的完整 inspect 不变。然后用 Portainer 正常重部署刚读回的原 Compose 文件（不拉取、不强制、不裁剪）。`api` 容器再次被替换，实际镜像 ID 和标签均回到旧值；`worker` 仍未变化。因此，运行时换标签不能作为能够经受重部署的换标签更新接入队列。这里的整栈请求只用于专属环境的反例验证，不是部分绑定任务的写入路径。

另一项已有对照表明，直接修改 Stack 声明又可能重建未绑定的 `worker`。这两项反例排除了已测 CE 路径，不是所有 Portainer API 均不可行的证明，也不能推出 BE webhook 的行为。BE 路径需要获许可的专属 2.45.4 实例验证。

### 单独复测：只改 `api` 的标签，普通 Stack 更新是否重建 `worker`？

用 `RT_RUN_REAL_PORTAINER_TESTS=1 RT_STACK_BATCH_PROBE=stable backend/.venv/bin/python backend-go/compat/portainer/isolated.py`，再将 `stable` 换为 `moved`。每组启动全新的 CE 2.45.4、Docker 引擎和 Stack，不先执行容器重建。两组发送相同的 `PUT /api/stacks/{id}`：只把 `api` 从 Alpine 3.20 改为 3.21；`worker` 声明保持 3.20，`repullImageAndRedeploy=false`、`prune=false`。均为 HTTP 200，以下结果按 Docker inspect 核实，而不是从返回码推断。

| 请求前 `worker` 的本地 3.20 标签 | `api` 结果 | `worker` 容器 ID（缩写） | `worker` 实际镜像 ID 和启动时间 |
|---|---|---|---|
| 仍指向正在运行的镜像 | 更新到 3.21 | `fa398e6b` → `fa398e6b` | 均未变 |
| 人工重标到 3.21 镜像，原容器仍运行旧镜像 | 更新到 3.21 | `7746a080` → `86a121a8` | `d9e853e8` → `bc214871`，启动时间也改变 |

结论：本次普通 Stack 更新**不是无条件重建所有容器**。本地标签未变时，未修改的服务保留原容器；本地标签已改变时，即使 YAML 中该服务完全未动，也可能被重建。第二行测试的是本地镜像变化，不是仅远端仓库发布新摘要，也不是 BE 或 Swarm 的批量更新入口。

### CE 2.45.4：从指定快照恢复两个副本

`RT_RUN_REAL_PORTAINER_TESTS=1 RT_STACK_MULTI_REPLICA_PROBE=1 backend/.venv/bin/python backend-go/compat/portainer/isolated.py` 先部署两个 `api` 副本，再用管理员接口重复确认同一更新前快照，只入队一个恢复任务。新进程按 Compose 编号核对两个副本的原生 ID 和配置，逐个通过 Portainer API 恢复。队列就绪核验成功后，独立 Docker inspect 用任务保存的两个新 ID 验证旧镜像、名称、标签、挂载与环境；未绑定 `worker` 的完整 inspect 和 Stack 保存的原文均不变。单副本相同流程回归通过。

增加 `RT_STACK_REPLICA_RESTORE_RECEIPT_FAIL=1`：仅修改第二副本的重启策略后，旧指纹返回 `409`，排队任务未被领取。恢复原策略后，测试令 SQLite 拒写第二份候选创建回执；第一副本已恢复，第二副本的原容器仍运行部署后的镜像，候选没有启动。再次重开数据库并运行中断恢复后，任务仍为 `needs_attention`、一次尝试、一份回执，不能重新领取。没有发送整栈更新或 SSH 命令。这是同标签恢复验收，不证明部分绑定的换标签声明能够持久化。

### CE 2.45.1 / 2.45.4：全绑定请求的拉取策略

两版服务端的 `stack_update.go` 都将 `RepullImageAndRedeploy || PullImage` 用作拉取并重部署的开关。Go 的整栈 PUT 发送当前字段 `repullImageAndRedeploy`，并为旧客户端对接的服务端保留同值 `pullImage`。更新为 `true`，恢复为 `false`；不增加请求或版本探测。HTTP 测试分别断言两个动作的实际载荷。旧服务端兼容字段保留，不代表已在更早版本验收。

设置 `RT_RUN_REAL_PORTAINER_TESTS=1` 运行 `backend/.venv/bin/python backend-go/compat/portainer/isolated.py`：默认使用 2.45.1，另加 `RT_STACK_FULL_CE_2454=1` 使用 2.45.4。两次均经过队列审批、整栈更新、就绪观察、指定快照恢复和原生镜像 ID 核对；只选 `api` 时整栈写入在记录修改前被拒。这不是部分绑定换标签的替代路径。

### BE 2.45.1（Podman 5.4.2 / cgroup v2 edge 节点）：容器 Webhook、recreate 与 Go 全流程实测

在专属隔离的 Portainer BE 2.45.1（`ServerEdition=EE`）`edge` 节点（底层 Podman Engine 5.4.2 / Linux 6.12 / cgroup v2 `crun`）上，使用 `reg.aoodc.com/library/alpine:3.20` 与 `3.21` 实测：

1. **BE 容器 Webhook（`POST /api/webhooks` `WebhookType=2` + `POST /api/webhooks/{token}?tag=3.21`）**：创建 webhook 返回 `200`，但触发在 Podman 5.4.2 + cgroup v2 上返回 `500`（`Start container error: Error response from daemon: crun: cannot set memory swappiness with cgroupv2: OCI runtime error`），原因是 Portainer 服务端内部将 Podman inspect 返回的 `HostConfig.MemorySwappiness: 0` 回填到新建容器请求中。直接调用 BE `POST /api/docker/{ep}/containers/{id}/recreate` 报相同 `500` 错误。同时核实 Stack 原文未变化、未绑定 `worker` 未被触碰，再次证实 BE 容器 webhook 不会持久修改 Stack Compose 声明，不可作为部分绑定换标签的 Stack 更新入口开放。
2. **Go 队列全流程实时验收（`TestLivePortainerBEEdgeStackLifecycle`，`RT_RUN_PORTAINER_BE_LIVE=1 go test -race -count=1`，88.97s 全绿）**：
   - `StackEngineIdentity` 两次读取一致（`podman-compat-v1:...`），稳定抵抗 Podman `/docker/info` 随机 ID 漂移；
   - 部分绑定改标签（仅绑定 `api` 升级 `3.21`）在写检查点前严格 fail-closed 拒绝（`ErrUnselectedStackPull`）；
   - 全绑定端到端经队列审查、审批、提交、就绪收敛至固定 digest（`reg.aoodc.com/library/alpine@sha256:bc2148...`，原生双容器切换为新 `ImageID`），再经错指纹 `409`、解绑 `worker` 拦截 `409` 与合法 `rollback` `202` 恢复双容器回原 `3.20` `ImageID`；测试结束自动删除隔离 Stack，节点零残留。
