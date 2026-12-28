# 交接报告：Rancher v2.11 业务对齐 — P5 已完成，下一步 P4b

> 交接时间：2026-12-27 23:20（本机时间）。本文写给接手执行的 agent。
> 请按第 1–5 节的顺序读完再动手；**不要直接改代码**，工作方式见第 2 节。
> 文中所有「现状」都是交接时实测的，不引用文档自述。行号、PID 会随操作变化，使用前重新确认。

## 0. 一分钟速览

- **任务**：按 Rancher v2.11.0 的业务逻辑改造 Kcloude。三条硬性要求见第 1 节，优先级最高。
- **代码**：`/Users/atap/Code/project/web/kcloude`，分支 `rancher-v2.11-alignment`，HEAD `2b693d3`，除本交接报告（未提交、未跟踪）外工作区干净。**没有配置 git 远端**，提交只在本地。
- **进度**：S0、P0+、P1、P2、P3、P4（第一至三阶段）、P5 已完成并提交。P5 于 2026-12-27 收尾完成。
- **下一步**：**P4b 应用 / GitOps 收尾与独有功能改造**（计划在 `docs/superpowers/plans/2026-12-27-remaining-execution-plan.md` §4）。之后依次 P6 → P8 → P9 → P10 → P7。
- **暂停点**：P5 汇报后用户还没有回答两个待决问题（第 8.2 节），也还没有明确说「开始 P4b」。接手后先向用户确认是否开工，并请他一并回答这两个问题。

## 1. 任务与硬性要求

`/Users/atap/Code/project/web/计划.md` §0 的三条硬性要求（原文）：

1. **Web 界面不模仿 Rancher**，以 Kcloude 自己的风格为主。
2. **Kcloude 要实现所有 Rancher 的业务功能**。已实现但业务逻辑与 Rancher 不同的，以 Rancher 为准；只要求最终业务逻辑一致，代码实现思路可以不同。
3. **Kcloude 有而 Rancher 没有的功能保持不变**。

第 2、3 条的边界按 `计划.md` §6 的「Kcloude 独有功能处置表」执行。

通用修改规则（`计划.md` §9）里最容易被违反的几条：

- **不允许假成功**：不得只更新状态字段而不执行真实动作；依赖错误不得吞掉后返回 200。
- K8s 真实资源必须从 Kubernetes API 查询或写入；MySQL 只存平台元数据、权限映射、审计、设置、任务记录。
- 下游 Kubernetes 操作以调用者身份执行（impersonation）；后台任务可以用系统身份，但要限定范围并审计。
- 无真实环境验收的功能：代码与单测到位，接口与界面明确标注验收状态，不得静默当作已完成。
- 前端不得调用后端没有实现的 API。

验收总标准在 `计划.md` §14，门禁与提交节奏在 §13。

## 2. 工作方式（用户已确认的节奏，必须遵守）

每个阶段都是：**先出详细计划 → 等用户确认 → 实现 → 质量门禁 → 在当前分支提交 1 次 → 汇报 → 暂停，等用户确认后再进下一阶段。**

用户原话（供校准语气与尺度）：

> 先写出详细的执行计划，有问题就问我，执行完详细计划，不要急着开始改代码，等我下一步指示再开始执行

> 再过一遍计划看看还有什么问题吗？……不要修改代码，等我确认

> 开始 / 继续（确认后才进入执行）

- 汇报格式固定四段：**完成项；验收证据；未完成与未验收清单；下一阶段范围**。
- 已获准的环境操作：克隆外部仓库、用 OrbStack 新建临时集群。**其他新增环境资源（安装外部组件、占用新端口）要先说明再执行。**
- 旧数据不迁移、直接废弃；下线的表在文档里给出手工清理语句。
- 进度与证据写进 `docs/RANCHER_BUSINESS_ALIGNMENT_PLAN.md`（每个阶段一节「x.0 当前实施进度」），矩阵状态写进 `docs/RANCHER_FEATURE_GAP_ANALYSIS.md`。
- 用户用中文沟通；代码注释、文档、提交信息都是中文。
- 提交信息格式：`type(scope): 中文摘要`，正文用列表说明改了什么、验收了什么、没验证什么。

## 3. 资料位置

### 3.1 Kcloude 仓库

`/Users/atap/Code/project/web/kcloude`，`go.work` 含 17 个模块。

| 服务 | 端口 | 模块目录 | 职责 |
| --- | --- | --- | --- |
| gateway | 8080 | `kcloude-gateway` | 转发、RBAC 判定入口、写操作审计 |
| auth | 9006（Kitex RPC 8881） | `kcloude-auth` | 用户、角色、Provider、Project、下游 RBAC 同步 |
| cluster | 9001 | `kcloude-cluster` | 集群、节点、清理钩子 |
| workload | 9002 | `kcloude-workload` | 工作负载、Helm App、Catalog |
| network | 9003 | `kcloude-network` | Service、Ingress、NetworkPolicy |
| storage | 9004 | `kcloude-storage` | PV / PVC / StorageClass / 快照 |
| config | 9005 | `kcloude-config` | ConfigMap、Secret、HPA |
| observability | 9007 | `kcloude-observability` | Monitoring / Logging 组件、告警事件、日志、事件中心 |
| ops | 9008 | `kcloude-ops` | 备份、巡检 |
| delivery | 9009 | `kcloude-delivery` | 自有 GitOps（P4b 下线）、发布台账 |
| operation | 9010 | `kcloude-operation` | 成本、工单 |
| system | 9011 | `kcloude-system` | 设置、通知渠道、Token |
| fleet | 9012 | `kcloude-fleet` | Fleet CRD 资源、Workspace RBAC |
| — | — | `kcloude-common` | 公共库（crud、k8s、search、middleware、netguard 等） |
| — | — | `kcloude-agent` | 集群内 Agent |
| 前端 | 5173（dev） | `kcloude-web` | React + Vite |

最近 5 次提交（新 → 旧）：

| 提交 | 内容 |
| --- | --- |
| `2b693d3` | feat(observability): P5 收尾 — 真实验收通过，修复告警/日志链路与权限缺口 |
| `6102a39` | docs: 剩余工作详细执行计划 v2.1 |
| `95f06ba` | chore(observability): P5 进行中代码检查点 |
| `ab4a0ec` | docs: P0+ 清单刷新 — 完整功能矩阵、复核结果与设计要点 |
| `6e1ed3f` | chore: 基线快照 — P1–P4 成果与 P5 进行中代码 |

### 3.2 Rancher 参考源码（只读）

都在 `/Users/atap/Code/project/web/` 下：

| 目录 | 版本 | 用途 |
| --- | --- | --- |
| `rancher/` | tag `v2.11.0`（`4b8ab8c`） | 业务逻辑依据 |
| `rancher-charts/` | 分支 `release-v2.11`（`93af14d`） | chart、values 默认值、系统项目 chart |
| `rancher-dashboard/` | tag `v2.11.0` | Rancher 前端行为（只看逻辑，不抄界面） |
| `rancher-webhook/` | tag `v0.7.0` | 校验规则 |
| `rancher-cis-operator/` | tag `v1.4.0` | CIS 扫描（P6） |
| `rancher-backup-restore-operator/` | tag `v7.0.0` | Rancher Backups（P6） |

prometheus-operator 的源码不在本地；P5 是按 v0.79.0 从 GitHub 临时核对的（`pkg/operator/rules.go`、`pkg/namespacelabeler/labeler.go`、`pkg/alertmanager/amcfg.go`）。

### 3.3 必读文档（按顺序）

1. `/Users/atap/Code/project/web/计划.md` — 上级计划：硬性要求、决策、阶段边界、独有功能处置表、执行节奏。
2. `docs/superpowers/plans/2026-12-27-remaining-execution-plan.md` — 接口级计划 v2.1。重点读 §0 约定、§4（P4b）、§10 横切登记要求、§11 执行顺序、§12 决策记录、附录「与计划.md 的差异点」、§13 复核记录。
3. `docs/RANCHER_BUSINESS_ALIGNMENT_PLAN.md` — 各阶段进度与证据；**§8.0 是 P5 的最新状态**。
4. `docs/RANCHER_FEATURE_GAP_ANALYSIS.md` — 功能矩阵（每项的状态、处置、验收方式）。
5. `backend/README.md`、`backend/.env.example`。
6. 仅供追溯：`docs/superpowers/plans/2026-12-25-p4-fleet-alignment.md`、`2026-12-25-p5-observability-alignment.md`、`2026-12-26-p5-execution-plan.md`。

### 3.4 文档里已经过时的地方（别被误导）

- `2026-12-27-remaining-execution-plan.md` 顶部基线写「HEAD `ab4a0ec` + 37 个未提交改动」，§1.3 和 §2.7、§3 把 P5 标为「未验收、未提交」——已过时，以 `RANCHER_BUSINESS_ALIGNMENT_PLAN.md` §8.0 为准。
- `RANCHER_BUSINESS_ALIGNMENT_PLAN.md` 开头「执行顺序与状态」表里 P5 一行仍写「代码基本完成，待修正、验收、收尾」——已过时。接手后的第一次提交顺手改掉这两处即可。
- `计划.md` §8 P4b 第 3 条写「集群级 Repo 与全局 ClusterRepo 并存」，但 v2.11.0 源码里没有集群级 Repo 类型，决策 Q14 定为只做全局仓库的启停与定时刷新（remaining plan 附录第 6 条）。
- `计划.md` 里 Support Bundle、Kubewarden 的条目已按决策 Q4 和源码事实改为不纳入（remaining plan 附录第 1、5 条），`计划.md` 对应文字尚未同步。
- remaining plan 里的文件行号是 2026-12-27 规划时记的，P5 改动后会漂移，用前重新 grep。

## 4. 当前进度

| 阶段 | 状态 | 证据 |
| --- | --- | --- |
| S0、P0+ | 完成 | `RANCHER_BUSINESS_ALIGNMENT_PLAN.md` 开头 |
| P1 认证 / RBAC / Project / 配额 | 已验收（遗留项排在 P7） | 同上 §4.0 |
| P2 集群导入 / Agent / kubeconfig | 已验收 | 同上 §5.0 |
| P3 K8s 资源面 | 已验收（遗留项排在 P7） | 同上 §6.0 |
| P4 Helm / Catalog / Fleet（第一至三阶段） | 已验收 | 同上 §7.0 |
| **P5 可观测性与通知** | **已验收并提交（`2b693d3`）** | 同上 §8.0 |
| P4b | 未开始 | remaining plan §4 |
| P6、P8、P9、P10、P7 | 未开始 | remaining plan §5–§9 |

### 4.1 P5 做了什么（细节看 §8.0）

- Monitoring、Logging、Alerting Drivers 三个组件按 Rancher v2.11 对齐版本走 Helm 安装 / 配置 / 卸载；`remove-crds` 只删该 chart 的 CRD。
- PrometheusRule、ServiceMonitor、PodMonitor、AlertmanagerConfig、Flow、Output、ClusterFlow、ClusterOutput 都是真实集群资源。
- 告警事件从集群 Alertmanager 同步，支持确认与真实静默；日志经 Logging 组件 → Kafka → ES / MySQL；平台通知的 Webhook / 短信 / 邮件真实发送。
- 权限：Project 受限用户只见自身范围；集群级资源对 cluster-owner 开放；无关用户 403。
- 在 OrbStack 上做了完整的真实验收（告警全链路、日志链路、通知、权限矩阵、卸载语义）。

### 4.2 P5 改变了哪些别人会碰到的行为

这些已经在代码里，后续阶段写代码时要知道：

1. **`LiveResourceConfig.ProtectedNamespaceWritable`**（`kcloude-common/k8s/live_resources.go`）：允许 cluster-owner 在系统命名空间内写指定资源。目前只对 8 个监控 / 日志资源打开，原因是 ClusterFlow / ClusterOutput 必须落在 `cattle-logging-system`，集群级规则落在 `cattle-monitoring-system`。其他资源仍然「系统命名空间只允许管理员修改」。
2. **crud 旧表补 `identity_key` 列的迁移现在真的会执行**（`kcloude-common/crud/crud.go`）。修复前所有旧表都因为 SQL 语法错误失败并打告警。影响：服务重启时会对缺 `identity_key` 列的表执行 `ALTER TABLE`，失败（例如已有重复值）只记日志并退回应用层唯一性校验。本机开发库的 `observability_logs` 有重复 `name`，唯一索引建不起来，属于已知情况。
3. **Monitoring / Logging 命名空间在安装或升级时归入 System 项目**（`kcloude-observability/cmd/server/helm.go` 的 `ensureStackNamespace`）。
4. **静默请求里的 `cluster` 只用于定位集群**，不再作为标签匹配条件（`alertmanager.go` 的 `buildAlertmanagerSilenceRequest`）。
5. **写保护只在创建 / 更新时校验内容**，删除直接放行到 RBAC（`monitoringRuleWriteGuard`、`loggingResourceWriteGuard`）。

## 5. 下一阶段：P4b

目标（remaining plan §4 开头）：处置表第 1–3 行落地；Fleet、Helm、Catalog 与 Rancher 复核补差；D26 验收。对应矩阵 G01–G09、F13、D26。

| 小节 | 内容 | 一句话要点 |
| --- | --- | --- |
| 4.1 | 自有 GitOps 下线（G04） | 删 `kcloude-delivery` 的 gitops 代码、路由、别名、前端页面；表 `delivery_gitops_apps` 从种子移除并手工 `DROP` |
| 4.2 | 发布管理改用工作负载接口（G05） | workload 新增 3 个内部接口（rollback / pause / image），delivery 改为调用它们；顺带完成 E01 的「回滚到指定版本」「暂停 / 恢复」 |
| 4.3 | HPA 本地评估下线与原生 HPA 补齐（F13） | 平台不再写任何 Deployment 的 `spec.replicas`；`config_hpas` 一表两用要保留 |
| 4.4 | Fleet 补齐（G03、G09） | GitRepo 字段对齐 Fleet v0.12.0；`forceSyncGeneration` 是 spec 字段；集群 ↔ workspace 归属、自动注册、二次注册 409 |
| 4.5 | Catalog / Helm 补齐（G01、G02、G07、G08） | 仓库启停与定时刷新退避；Helm 的 16 项操作选项；rollback 改为按 Rancher 方式（读目标 revision 后做 upgrade） |
| 4.6 | 集群删除清理（D26） | Fleet 服务的 `ClusterCleanup` 钩子 |
| 4.7 | 下线与变更清单 | 文档必须列出删掉的表、接口、页面、RBAC、环境变量、种子 |
| 4.8 | 验收清单 | 7 条，见原文 |

P4b 验收清单（原文，remaining plan §4.8）：

1. 旧入口全部消失、无残留路由；`go build` / `test` / 前端构建通过。
2. 发布单回滚 / 暂停后 K8s 中 Deployment 真实变化；台账状态由只读同步得出。
3. HPA：平台不再改副本数；完整指标与 `behavior` 真实写入。
4. Fleet：双集群注册、去重 409、`force-sync`、暂停 / 恢复、correct-drift 影响范围提示、Agent-only 集群自动注册。
5. Helm：仓库启停与定时刷新退避、16 项选项、Project + 自动建 Namespace、多 chart、rollback 新语义、Project 视图。
6. 删除集群后 Fleet 侧无残留。
7. 权限矩阵相关项通过。

### 5.1 开工前必须知道的事

1. **`delivery_gitops_apps` 现在仍在用**（`kcloude-delivery/cmd/server/main.go`、`gitops_loop.go` 等 5 处引用）。P5 清理时没有删它；要在 4.1 删完代码之后再 `DROP`。P5 实际删掉的旧表只有 `observability_alert_rules`。
2. **HPA 验收需要 `metrics.k8s.io`**。OrbStack 当前没有 metrics-server（实测 `kubectl top` 不可用），Rancher Monitoring 的 prometheus-adapter 只提供 `custom.metrics.k8s.io`。安装 metrics-server 属于新增环境资源，按第 2 节先向用户说明。
3. **Fleet 双集群验收需要第二个集群**。用 OrbStack 新建临时集群已获准，验收后删除。当前 OrbStack 没有安装 Fleet。
4. **平台里有一条 `docker-desktop` 集群记录显示 Healthy，但那个集群并没有在运行**（Docker Desktop 的 Kubernetes 没启动）。它正好可以用作 4.6「删除集群后 Fleet 侧无残留」的验收对象，或直接清掉。
5. D26 的代码（`cleanupServiceURLs()` 含 fleet 与 system）已在 P5 完成，P4b 只做验收。
6. 新增模块或资源必须完成 remaining plan §10 的 10 项登记（`knownAPIModules`、`resourceScope`、内置角色规则、网关表、前端模块表、清理钩子、种子、文档、矩阵）。未登记模块默认拒绝。
7. 异步动作遵循 §0.3：写意图 + generation，状态只在 status / conditions，禁止用进程内 map 当任务状态（现有 `stackJobs`、`backupJobs` 是反例，新代码不要照抄）。

### 5.2 建议的起步顺序

1. 读完第 3.3 节的文档。
2. 把 remaining plan §4 的每一条与当前代码逐项对一遍（行号已漂移），列出与计划不符或计划没写到的情况。
3. 按 §0.1 的接口条目格式写出 P4b 的执行级计划，连同上面第 5.1 节的几个环境问题和第 8.2 节的两个待决问题，一起交给用户确认。
4. 确认后再动代码。

## 6. 本机环境现状（2026-12-27 23:15 实测）

### 6.1 运行中的进程

- **后端**：13 个服务的二进制在 `/tmp/kcloude-bin/`，日志在 `/tmp/kcloude-logs/<服务名>.log`。全部 HTTP 端口 `healthz` 返回 200。
- 只有 `kcloude-observability`（screen 会话 `kcloude-obs`，端口 9007）和 `kcloude-system`（screen 会话 `kcloude-system`，端口 9011）在 P5 期间重启过。其余 11 个是最初那个启动脚本拉起的孤儿进程，原来的 `kcloude-backend` screen 会话已经不存在；它们跑的是 19:23–19:24 构建的二进制，**不含之后对 `kcloude-common` 的改动**（第 4.2 节第 1、2 条）。
- **前端**：Vite 开发服务器，端口 5173，screen 会话 `kcloude-web`，日志 `/tmp/kcloude-logs/vite.log`。
- **入口**：网关 `http://127.0.0.1:8080`（监听 `0.0.0.0:8080`，供集群内 Agent 经 `host.docker.internal` 回连）。

运行中的实例依赖下面这些环境变量。`scripts/start-all.sh` 默认只导出前三个，其余必须自己补上，否则 Agent 连不上、私有地址 Webhook 被拒、Monitoring 安装会卡在 hook：

| 变量 | 当前取值 | 作用 |
| --- | --- | --- |
| `REDIS_ADDR` | `127.0.0.1:16379` | Redis |
| `ES_URL` | `http://127.0.0.1:19200` | Elasticsearch |
| `KAFKA_BROKERS` | `127.0.0.1:19092` | Kafka（平台进程访问） |
| `GATEWAY_LISTEN` | `0.0.0.0:8080` | 网关监听地址 |
| `KCLOUDE_AGENT_SERVER_URL` | `ws://host.docker.internal:8080` | 生成 Agent manifest 时的回连地址 |
| `ALLOW_PRIVATE_WEBHOOKS` | `1` | 本地联调允许向 127.0.0.1 投递 Webhook |
| `LOGGING_KAFKA_BROKERS` | `host.docker.internal:19094` | 集群内 fluentd 访问宿主机 Kafka；不设则不创建日志流水线 |
| `OBSERVABILITY_KUBECTL_REPOSITORY` / `TAG` | `kcloude-kubectl-hook` / `v1.33.9` | chart 内 kubectl hook 镜像（本机已有该镜像）；默认 kuberlr 在 K8s 1.37 上找不到 kubectl |

仓库里没有 `backend/.env` 文件，这些变量都是启动时在命令行给的。

### 6.2 中间件（Docker，`backend/deploy/docker-compose.yml`）

| 容器 | 宿主机端口 | 说明 |
| --- | --- | --- |
| `kcloudde-mysql` | 13306 | 库 `kcloudde`，开发口令在 compose 文件里 |
| `kcloudde-redis` | 16379 | |
| `kcloudde-kafka` | 19092（平台用）、19094（集群内 Pod 用） | `message.max.bytes` 已放宽到 10MB |
| `kcloudde-es` | 19200 | 单节点，无鉴权 |

### 6.3 集群

- **`orbstack`**：单节点，Kubernetes `v1.37.2+orb1`。平台通过 Agent 接入（`kcloude-system/kcloude-agent` Deployment）。P4b 的验收都在它上面做。
  - 已安装：Monitoring（`rancher-monitoring` v10、`rancher-monitoring-crd` v12，均 deployed），按决策 Q2 保留。
  - 命名空间：`cattle-monitoring-system`、`cattle-logging-system` 已带 `field.cattle.io/projectId=system` 标签；另有 `cattle-dashboards`、`kcloude-system`。
  - 未安装：Logging（卸载后按设计保留了 `rancher-logging-crd` release 和 14 个 logging CRD）、alerting-drivers、Fleet、metrics-server。
- **`docker-desktop`**：context 存在，但集群没在运行。

### 6.4 账号与凭据

- 平台里只剩 `admin` 一个用户；P5 的测试用户、测试项目、测试命名空间都已删除。
- 所有用户登录都需要 MFA（TOTP）。登录接口 `POST /api/auth/login`，请求体 `{username, password, otp}`，返回 JWT，**有效期只有几小时**（交接时 `admin.token` 在 2026-12-28 03:26 过期）。
- 凭据文件在 `/tmp/kcloude-logs/`（权限 600）：`admin.password`（只有口令）、`admin.mfa`（只有 TOTP 密钥）、`admin.token`。**不要把内容打印到对话或文档里。**
- `/tmp` 在重启后可能被系统清理。平台没有第二个管理员，凭据丢失后的恢复路径没有验证过——请提醒用户另行保存这两个文件。

### 6.5 可复用的辅助脚本（都在 `/tmp/kcloude-logs/`）

| 文件 | 用途 |
| --- | --- |
| `p5_tools.py` | `python3 p5_tools.py <users.txt> <tokens.txt> <base_url> <enroll\|login>`：为用户绑定 MFA 并换取带 otp 的令牌；`login_otp` / `totp` 两个函数可直接复用 |
| `sql.sh` | `bash sql.sh "SQL"`：经 MySQL 容器查库。中文会显示成 `?`，要看中文用 `docker exec kcloudde-mysql mysql --default-character-set=utf8mb4 -uroot -proot kcloudde ...` |
| `restart_obs.sh` | 重启 observability：把 `/tmp/kcloude-bin/kcloude-observability.new` 换上并在 screen 里拉起 |
| `p5_stack_action.sh` / `p5_jobwait.sh` | 触发组件 install / configure / uninstall / remove-crds 并轮询任务状态 |
| `crb_audit.py` | 列出下游集群里 `kcloude-crtb-*` / `kcloude-prtb-*` 绑定并标出失效用户 |
| `r3f_snapshot.sh` | 组件 release、CRD、命名空间、用户 CR 的快照 |
| `p5_httpsink.py` / `p5_smtpsink.py` | 本地 HTTP / SMTP 接收器，验证通知真实投递用（当前已停止） |
| `p5-*.sh`、`req-*.json` | P5 验收用的一次性脚本与请求体，可作写法参考 |

## 7. 操作手册

**全部重启**

```bash
cd /Users/atap/Code/project/web/kcloude
export REDIS_ADDR=127.0.0.1:16379 ES_URL=http://127.0.0.1:19200 KAFKA_BROKERS=127.0.0.1:19092
export GATEWAY_LISTEN=0.0.0.0:8080 KCLOUDE_AGENT_SERVER_URL=ws://host.docker.internal:8080 ALLOW_PRIVATE_WEBHOOKS=1
export LOGGING_KAFKA_BROKERS=host.docker.internal:19094
export OBSERVABILITY_KUBECTL_REPOSITORY=kcloude-kubectl-hook OBSERVABILITY_KUBECTL_TAG=v1.33.9
bash scripts/start-all.sh     # 会先 pkill /tmp/kcloude-bin/ 下的进程和 5173
# 起来后确认环境变量真的传进去了：
ps eww -o command= -p "$(lsof -ti tcp:9007 -sTCP:LISTEN)" | tr ' ' '\n' | grep -c '^LOGGING_KAFKA_BROKERS='
```

`scripts/start-all.sh` 的行为我没有在本次交接前重新通读，用前先看一遍脚本本身。

**重启单个服务**（以 observability 为例）

```bash
cd /Users/atap/Code/project/web/kcloude/kcloude-observability && go build -o /tmp/kcloude-bin/kcloude-observability.new ./cmd/server
bash /tmp/kcloude-logs/restart_obs.sh
```

**门禁**（每个阶段结束必跑）

```bash
cd /Users/atap/Code/project/web/kcloude
bash scripts/build-all.sh        # 各模块 go build ./...
bash scripts/test-all.sh         # 各模块 go test ./...
(cd kcloude-web && npm run build)
gofmt -l $(git diff --name-only | grep '\.go$')   # 应无输出
```

**拿管理员令牌**

```bash
python3 - <<'EOF'
import sys; sys.path.insert(0, "/tmp/kcloude-logs")
import p5_tools
user = "admin"
password = open("/tmp/kcloude-logs/admin.password").read().strip()   # 文件里只有口令
secret = open("/tmp/kcloude-logs/admin.mfa").read().strip()          # 文件里只有 TOTP 密钥
token, state = p5_tools.login_otp("http://127.0.0.1:8080", user, password, secret)
print(state)
open("/tmp/kcloude-logs/admin.token", "w").write(token)
EOF
```

**调平台接口**：`curl -H "Authorization: Bearer $(cat /tmp/kcloude-logs/admin.token)" http://127.0.0.1:8080/api/...`。需要集群范围的接口，**`cluster=<name>` 必须放在 query 参数里**；只放在请求体里会被网关判 403「访问该资源需要指定 cluster 参数」。

## 8. P5 留下、会影响后续工作的事项

### 8.1 已知问题（记录在案，未处理）

- 组件任务队列 `stackJobs` 在进程内存里：任务执行中可能仍显示 Pending，服务重启丢失状态。
- chart 下载没有重试；Kafka 日志消费是单消费者顺序写（积压时约 110 行 / 秒）；ES 停机期间的数据不会回填到 ES。
- 用户 API（`/api/security/users`）不默认 `status`，创建用户必须显式传 `Active`，否则登录提示「账号已被禁用」；更新按数字 id 做 PUT。
- 告警事件记录里 `alertmanagerState` 保留告警消失前的最后状态（例如 `active`），与 `status=Resolved` 不一致，只影响展示。
- 删除用户后，下游集群里的绑定会自动清掉（P5 实测）；但历史上已删除用户 `p4restricted`、`alice` 曾留下 `kcloude-crtb-*`，P5 已手工删除。原因未查。

### 8.2 待用户决策（P5 汇报时提出，尚未回答）

1. 「告警默认不带 `namespace` 标签」是否接受为最终行为？这是 Rancher 自身的已知问题（rancher/rancher#41585，仍 open）：operator 给每条 AlertmanagerConfig 路由追加 `namespace="<所在命名空间>"`，而告警是否带该标签取决于 Prometheus 的 `enforcedNamespaceLabel`（Rancher 默认留空）。另一种选择是在 P7 给规则创建表单加一句提示。不建议改默认值：`enforcedNamespaceLabel` 会打断 chart 内置的集群级告警，`alertmanagerConfigMatcherStrategy: None` 会让空匹配路由变成全集群兜底。
2. `cluster-member` 角色模板不含 `logs` / `logginginstances`，集群成员看不到日志中心。Rancher 也没有；要不要补属于 Kcloude 自己的扩展，由用户定。

### 8.3 与 Rancher 不同、留给后续阶段的点

- **项目网络隔离默认开启**：kcloude 给每个项目命名空间都建 `np-default`；Rancher 只有集群开启 `enableNetworkPolicy` 才这样。Rancher 的这个开关排在 P9 的集群模型里（矩阵 C08）。P5 为了让 Monitoring 能到达项目内 Pod，把组件命名空间归入了 System 项目——这是采用 Rancher 文档对隔离的处理方式，偏离了 Rancher 默认的 `system-namespaces` 列表。
- `cluster-member` 的 `logs` 权限见 8.2。

### 8.4 P5 没有做端到端验证的

- 企业微信、Slack、PagerDuty 通知渠道（没有真实接收端，只验证了参数校验与失败路径）。
- AlertmanagerConfig 的邮件接收器（平台通知渠道的 SMTP 发送已验证）。

## 9. 踩过的坑（省你时间）

**Shell 与工具**

- zsh 下未加引号的 `$VAR` 不会按空格分词；glob 没有匹配项时整条命令直接失败（`zsh: no matches found`）。复杂命令写成脚本文件再执行。
- Bash 工具里前台 `sleep` ≥ 25 秒会被拦。等待条件用 `until` 循环并放到后台，或分段轮询。
- MySQL 客户端默认字符集会把中文显示成 `?`，读中文加 `--default-character-set=utf8mb4`。

**Kubernetes / Helm**

- `kubectl apply` 改不了不可变字段：对已完成的 Job Pod 执行 apply 会静默失败，要删了重建。
- Helm release Secret 的 `data.release` 必须是 base64 文本的 gzip(json)；通过 JSON patch 写入时要双重 base64。
- chart 里的 `patch-sa` hook 用 kuberlr 镜像，在比它新的 Kubernetes 上找不到 kubectl；用 `OBSERVABILITY_KUBECTL_REPOSITORY/TAG` 覆盖。
- OrbStack 的 Pod 通过 `host.docker.internal` 访问宿主机端口；它和宿主机共用 Docker 镜像仓库（宿主机 pull 好镜像，Pod 就能直接用）。NetworkPolicy 生效时表现是 `connection refused` 而不是超时。

**平台本身**

- 网关 RBAC 判定看 query 里的 `cluster` 参数（见第 7 节）。
- 所有登录都需要 MFA；JWT 几小时就过期，长任务中途要重新换取令牌。
- 用户的 `clusters` 白名单不能传空数组（400），用「全部」。
- Alertmanager 要等告警的 `endsAt`（最后一次评估后约 4 分钟）过了才判定恢复并发 resolved；平台同步再经过约 1 分钟的宽限才把事件标成 Resolved。验证「恢复」时别等太短。
- 通用列表接口（`/api/<module>/<resource>`）的模糊搜索参数是 `keyword`；传 `?rule=...` 不会过滤，结果里会混进别的记录。
- 开发库 `observability_logs` 里有历史重复数据，不要拿它验证唯一性约束。

**外部**

- 从 GitHub raw 下载源码偶发超时，重试即可。
- Docker Hub 拉镜像慢，先用镜像源在宿主机 pull。

## 10. 接手后要向用户确认的问题

1. 是否现在开始 P4b？（P5 之后按约定处于暂停状态。）
2. 第 8.2 节的两个待决问题。
3. P4b 需要的环境新增项是否同意：在 OrbStack 安装 metrics-server（HPA 验收）、新建第二个 OrbStack 临时集群（Fleet 双集群验收，`计划.md` §13 已获准）、安装 Fleet。
4. 凭据文件（第 6.4 节）是否已另行保存。
