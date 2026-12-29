# Kcloude × Rancher v2.11.0 对齐：剩余工作详细执行计划（v2.1，已按推荐定稿并复核）

> 上级计划：`/Users/atap/Code/project/web/计划.md`（决策与阶段边界以它为准）。本文件把它落到**接口级**：已完成的模块接口、剩余模块、每个模块需要的接口、每个接口的业务逻辑、验收标准与边界。
> 基线：Rancher tag `v2.11.0`（`4b8ab8c`）；Kcloude 分支 `rancher-v2.11-alignment`，HEAD `ab4a0ec`（P0+）+ 37 个未提交改动（P5 代码）。
> 状态核对时间：2026-12-27。所有「现状」均按当前工作树核对，不引用文档自述。
> 本文件只做计划，**不改代码**。v1 的 14 个确认项已全部按推荐答案定稿（见 §12 决策记录）；收到开工指示后才动代码。

---

## 0. 约定

### 0.1 接口条目格式

每个接口按下面的字段描述，缺一不可：

| 字段 | 含义 |
| --- | --- |
| 路径 | 方法 + 路径。沿用 Kcloude 现有 REST 约定：`/api/<module>/<resource>`、`/:id`、`/:id/:action`（动作为 `POST`） |
| 权限 | RBAC 资源名 + 动词 + 作用域；是否要求内置角色 |
| 请求 / 响应 | 关键字段；异步动作的响应只表示「意图已受理」 |
| 逻辑 | 按顺序列出必须做的步骤（校验 → 副作用 → 落库 → 审计） |
| 标准 | 可验证的完成定义（接口层、K8s/外部系统层、审计层） |
| 边界 | 不做什么、什么情况返回什么错误、未验收时如何标注 |
| 依据 | Rancher v2.11.0 源码位置（业务逻辑来源） |
| 验收 | OrbStack 真实验收 / 单测 / 单测 + 未验收 |

### 0.2 错误码约定（与现有代码保持一致，新接口不得另起一套）

| 码 | 用途 | 例 |
| --- | --- | --- |
| 400 | 参数或业务校验失败，响应带 `reason` 字符串 | 版本不支持、字段缺失 |
| 401 / 403 | 未登录 / 无权限；403 必带原因 | 不是 cluster-owner |
| 404 | 对象不存在 | 集群、快照、报告 |
| 409 | 冲突：已存在、被引用、同名任务在运行 | Cloud Credential 被 machine pool 引用 |
| 412 | 前置条件不满足 | Monitoring 未安装、CRD 不存在、集群未就绪 |
| 422 | 等价于 webhook 校验失败（rancher-webhook 规则） | etcd 节点数为偶数 |
| 500 / 503 | 内部错误 / 依赖不可达（下游集群、S3、云 API） | Agent 未连接 |

### 0.3 异步动作的统一表达（Rancher 约定，Kcloude 必须等价）

1. **写意图 + generation**：动作把意图写入 spec（`generation` 计数器或注解）后立即返回 2xx，不等执行结果。
2. **状态只在 status / conditions**：执行进度与结果由后台控制器写回条件（`Ready`、`Reconciling`、`Stalled`、`Uploaded` 等），接口和前端只读条件，不伪造「已完成」。
3. **幂等**：同一 generation 重复提交不重复执行；失败可重试（递增 generation）。
4. **禁止进程内 map 作为任务状态**（现有 `stackJobs`、`backupJobs` 是进程内 map，只能单实例；新增模块一律落库或落 K8s 条件）。

### 0.4 每个接口的通用完成标准（不在每个条目里重复）

- 鉴权：网关 RBAC + 服务内二次校验资源归属；下游 K8s 操作以调用者身份 impersonation。
- 真实资源：状态来自 K8s API / 外部系统，不来自 MySQL 的静态字段。
- 审计：所有写动作（成功与失败）写审计，带操作者、资源类型、资源 ID、集群、结果、原因。
- 失败语义：依赖错误不得吞掉后返回 200。
- 前端：只调用已实现的接口；未实现/未验收的能力在界面标注，不显示为可用。
- 单测：至少覆盖 权限拒绝、参数校验、状态迁移、依赖失败 四条路径。

### 0.5 标注

- 【已定】原待确认项，已按推荐定稿，决策依据见 §12。
- 【设计】属于 Kcloude 的实现选择，业务结果与 Rancher 一致，实现方式自定。
- 【未验收】无真实环境，只能代码 + 单测，界面和接口响应需带 `acceptance: unverified` 标记。

---

## 1. 现状快照（2026-12-27 实测）

### 1.1 提交与环境

| 项 | 实际情况 |
| --- | --- |
| 已提交 | `6e1ed3f` S0 基线；`ab4a0ec` P0+ 清单刷新 |
| 未提交 | 37 个文件（+1442 / −1749，另有 6 个新文件 1412 行）= P5 代码：A1、A2、B1–B5、C1–C7、D1–D5、E1 |
| 本机服务 | **没有任何 kcloude 服务在运行**（8080、9001–9012 均无监听）；Docker 里没有 MySQL / Redis / ES / Kafka 容器 |
| OrbStack | 单节点 `v1.36.5+orb1`；**无 `kcloude-system` 命名空间（当前没有已注册集群）**；`cattle-monitoring-system` 里 rancher-monitoring 仍是旧一轮安装（未含 prometheus-adapter 与 Grafana root_url）；Logging 未安装；`p5-obs-test`（Kafka + alert-exporter）未清理；Fleet 未安装 |
| 工具 | 无 `helm` CLI（不影响，Kcloude 用 Helm SDK）；Go 1.26.8、Node 26 |

### 1.2 质量门禁（本次实跑）

| 门禁 | 结果 |
| --- | --- |
| `bash scripts/build-all.sh` | 16 个模块全部通过 |
| `bash scripts/test-all.sh` | 全部包 ok、0 失败（含 P5 新增的 uninstall_test、stack_test、monitoring_access_test、alertmanager_test） |
| `cd kcloude-web && npm run build` | 通过（仅 chunk 体积提示） |

### 1.3 阶段状态

| 阶段 | 状态 | 说明 |
| --- | --- | --- |
| S0、P0+ | ✅ 已提交 | — |
| P1 认证 / RBAC / Project / 配额 | ✅ 已验收 | 有 OrbStack 验收记录；遗留项排在 P7（A08、A09、B03 等） |
| P2 集群导入 / Agent / kubeconfig | ✅ 已验收 | — |
| P3 K8s 资源面 | ✅ 已验收 | 遗留项排在 P7（E01、F01、F04 等） |
| P4 Helm / Catalog / Fleet | ✅ 第一至三阶段已验收 | 收尾与独有功能改造在 P4b |
| P5 可观测性 | 🟠 代码完成、**未验收、未提交** | 文档（E2）、真实验收（F2）、清理（F3）未做 → §3 |
| P4b | 🟠 代码完成、待真实验收 | §4；实施记录见 §4.9 |
| P6 | ✅ 已验收 | §5；实施与验收记录见 §5.7 |
| P8 | ✅ 已提交 | 代码、本地 API 运行时验收与文档完成；真实节点/云驱动/S3/KMS/前端待验收 → §6 |
| P9 | ✅ 已实现并本地验收（模拟云） | 代码、单测、模拟云运行时验收与文档完成；真实云/前端浏览器待验收 → §7 |
| P10 | ✅ 已实现并本地验收（OrbStack/Docker Desktop，部分工具受限） | 统一集群工具安装器、专属页面与代理完成；NeuVector/Longhorn 完整就绪、alerting-drivers Docker Desktop arm64 与浏览器待验收 → §8 |
| P7 | ⬜ 未开始 | 最后执行 → §9 |

---

## 2. 已完成的模块与接口清单

状态图例：✅ 已有真实验收记录；🟡 代码完成、未真实验收（P5）；🟠 已实现但矩阵标记为 partial/different，余项在对应阶段。

### 2.1 kcloude-auth（9006，模块 `security` / `auth`）

| 资源 / 接口 | 动作 | 矩阵 | 状态 |
| --- | --- | --- | --- |
| `auth-configs`（15 个 Provider，密钥 AES-GCM） | Provider 启停 / 测试 / 注销 | A04、A05 | ✅（协议级；生产 IdP 未验） |
| `auth/providers`、`/catalog`、`oauth/:provider/start\|callback`、`ldap/login`、`saml/:provider/metadata\|start\|acs\|slo`、`providers/:provider/refresh\|logout`、`groups/refresh` | 登录、回调、SLO、组刷新 | A04–A06 | ✅ |
| `users` | disable / enable / resetPassword；管理员保护 | A01 | 🟠 余项 P7 |
| `roles`（旧角色表）、`role-templates`、`global-roles`、`global-role-bindings`、`cluster-role-template-bindings`、`project-role-template-bindings` | CRUD；下游 CRB / RoleBinding 同步 | B01–B06、B08 | 🟠 余项 P7 |
| `principals`、`groups`、`group-members` | 搜索、刷新 | A06 | ✅ |
| `projects`、`project-namespaces`（含 `move`）、`project-quotas` | Project 生命周期、Default/System、配额、LimitRange、conditions | C01–C08 | ✅ |
| `tenants`、`checks`、`audit-logs` | Kcloude 自有租户；自研安全扫描；审计查询 | I04、J06 | checks 将在 P6 并入 ClusterScan |
| `profile`、`profile/logout`、MFA setup/enable/disable、`auth-settings` | 个人资料、改密、MFA | A10、A11 | ✅ |
| `/internal/rbac/authorize\|effective\|catalog\|fleet-workspace-sync`、`/internal/auth/principals/search`、`/internal/audit` | 网关鉴权、审计入口 | B16 | B16 默认拒绝 🟡（P5 A1） |

### 2.2 kcloude-cluster（9001，模块 `cluster` / `k8s`）

| 资源 / 接口 | 动作 | 矩阵 | 状态 |
| --- | --- | --- | --- |
| `clusters`（通用创建已禁用，只能 Agent 注册或 kubeconfig 导入） | selfcheck、sync、upgrade、upgradeKubernetes、upgradeAgent、resetRegistration、generateKubeconfig、revokeKubeconfig、shellTicket | D01–D12、D18 | ✅；D11 受控升级在 OrbStack 返回「不支持」 |
| `POST /api/cluster/import`、`/import-kubeconfig`、`/kubeconfig-contexts`、`clusters/:id/kubeconfigs` | 导入 | D01、D05 | ✅ |
| 公共入口：`/v1/agent/register\|connect`、`/v1/import/:clusterId/:file`、`/v1/cluster-shell`、`/v1/k8s-events` | Agent 注册、manifest、kubectl Shell、事件流 | D02、D03、D12、D16 | ✅ |
| `/internal/k8s-proxy/:clusterRef/*`、`/internal/kubeconfig`、`/internal/sync-cluster` | 隧道代理（Agent 模式 / kubeconfig 模式） | P02 | ✅ |
| `nodes` | cordon、uncordon、drain（PDB 429 退避、blockedReasons）、metadata（标签/注解/污点） | D08–D10 | ✅ |
| 通用资源：`/api/k8s/discovery`、`openapi/:group/:version`、`events`、`events/ticket`、`resources/apply\|diff`、`resources/:g/:v/:r[/:name]` | 动态资源 CRUD、多文档 YAML、dry-run、diff | J09、E09 | ✅；diff 为朴素 JSON 比较，余项 P7 |
| 集群删除清理 `cleanupServiceURLs()` | 现包含 fleet、system | D26 | 🟡（P5 A2 代码完成，P4b 验收） |

### 2.3 kcloude-system（9011，模块 `system`）

| 资源 / 接口 | 动作 | 矩阵 | 状态 |
| --- | --- | --- | --- |
| `settings` | CRUD | J01–J03 | 🟠 6 个键无消费方，P7 |
| `tokens`（API Token）、`tokens/revoke`、`/internal/verify-token` | 创建 / 吊销 | A08、A09 | 🟠 scope 为角色名列表，P7 改为继承用户权限 |
| `/internal/kubeconfig-tokens/*`、`/internal/verify-kubeconfig-token` | kubeconfig Token | D05 | ✅ |
| `license`、`webhook-config`、`webhook/test`、`notifications/test`、`/internal/notify` | Kcloude 自有 | J07、§6-5 | 通知渠道随 P5 改为 Alertmanager Receiver（C 部分已做） |

### 2.4 kcloude-workload（9002，模块 `workload`）

| 资源 / 接口 | 动作 | 矩阵 | 状态 |
| --- | --- | --- | --- |
| `deployments` | restart、rollback、logs（+ 编辑镜像、扩缩容） | E01 | 🟠 无暂停、回滚不能指定 revision、单主容器，P7 |
| `pods` | restart、logs、terminal、terminalTicket、events；`/v1/pod-terminal` WebSocket | E02 | 🟠 `terminal` 命名名不副实，P7 |
| `statefulsets`、`daemonsets`、`jobs`、`cronjobs`、`replicasets`（live） | scale / restart / rerun / trigger / toggle | E03–E07 | ✅ |
| `POST /api/workload/yaml` | 多文档 apply（SSA） | E09 | 🟠 无 dry-run/diff，P7 |
| `catalog-repos`（仅全局；helm/oci/git） | refresh、info、icon | G01 | 🟠 缺 `enabled` 开关与定时刷新，P4b |
| `helm-apps` | values、history、upgrade、rollback、uninstall | G02 | 🟠 16 项操作选项缺失，P4b |
| `helm-operations`（异步队列） | logs、retry | G02 | ✅ |
| `GET /api/workload/namespaces` | — | — | ✅ |

### 2.5 kcloude-network（9003）/ kcloude-storage（9004）/ kcloude-config（9005）

| 资源 / 接口 | 动作 | 矩阵 | 状态 |
| --- | --- | --- | --- |
| `services`、`ingresses`（tls）、`policies`、`/api/network/controllers` | CRUD | F01–F05 | 🟠 F01 ExternalName/selector/labels，P7 |
| `volumes`（expand）、`classes`（setDefault）、`snapshots`（restore）、`persistent-volumes`、`snapshot-classes` | CRUD | F07–F10 | 🟠 F07/F09 余项 P7 |
| `configmaps`（data）、`secrets`（values、references、immutable） | CRUD | F11、F12 | ✅ |
| `hpas` | evaluate（本地评估） | F13 | 🟠 本地评估循环 P4b 下线 |
| `poddisruptionbudgets`、`limitranges`、`resourcequotas`（live） | CRUD | F14 | ✅ |
| `/api/config/project-resources`（SA + Token、Certificate、Registry、BasicAuth、SSH）、`serviceaccounts/token` | — | F15 | ✅ |

### 2.6 kcloude-fleet（9012，模块 `fleet`）

| 资源 / 接口 | 动作 | 矩阵 | 状态 |
| --- | --- | --- | --- |
| `fleet-settings`、`fleet-crd`、`fleet` | install、status、uninstall | G09 | ✅ |
| `workspaces`、`git-repos`（sync、pause、resume）、`bundles`、`bundle-deployments`（correct-drift）、`clusters`（注册/移除）、`cluster-groups` | — | G03、G09 | 🟠 correct-drift 只切开关、无跨 workspace 去重、Agent-only 集群不能注册，P4b |

### 2.7 kcloude-observability（9007，模块 `observability`）—— P5，🟡 全部未真实验收

| 资源 / 接口 | 动作 | 矩阵 |
| --- | --- | --- |
| `stacks`、`stacks/install\|uninstall\|remove-crds\|configure` | monitoring / logging / alerting-drivers 安装、卸载（保留命名空间与 CRD）、显式删 CRD、编辑默认通知 | H01、H07、H11 |
| `monitoring/query`、`query_range`、`overview` | 集群内 Prometheus 优先 → 外部回退 → 412；受限用户 `restricted` + `unavailable` | H02、H03、E14 |
| `prometheus-rules`、`service-monitors`、`pod-monitors`、`alertmanager-configs`（live CR，CRD 缺失 412） | CRUD | H04、H05 |
| `alertmanager/alerts\|silences\|sync` | 告警列表、真实 Silence | H05、H06 |
| `grafana/ticket`、`/v1/grafana/:cluster/*` | 票据换会话的 Grafana 入口 | H12 |
| `log-flows`、`cluster-log-flows`、`log-outputs`、`cluster-log-outputs`、`logging-instances`（live CR） | CRUD | H08 |
| `alert-events`（ack、silence、related-logs）、`logs`、`events`（事件中心）、`/internal/logs` | 告警历史、日志中心、事件中心 | H06、H09、H10 |
| 本地评估引擎、`alert-rules` 资源、`observability_alert_rules` 表、Kafka 告警消费者 | **已删除** | H04 |

### 2.8 Kcloude 自有（保留，不在对齐范围）

| 服务 | 资源 | 处置 |
| --- | --- | --- |
| kcloude-operation（9010） | `cost-rows`、`invoices`、`tickets`、`metering/refresh` | 全部保留 |
| kcloude-auth / system | MFA、登录限流、密码策略、License、日志 ES 检索 + MySQL 回退 | 全部保留 |
| kcloude-ops（9008） | `backups`（PVC 快照策略：run、restore、toggle）、`inspections`（run）、`backup-repository` | P6 对齐流程层 / 并入 ClusterScan |
| kcloude-delivery（9009） | `gitops-apps`（diff、sync、rollback）、`releases`（logs、rollback、pause） | P4b：gitops 下线；releases 改用工作负载接口 |

### 2.9 kcloude-gateway（8080）

前缀路由表、`/k8s/clusters/:clusterId/*` kubeconfig 代理、`/v1/*` 公共入口（含新增 `/v1/grafana/*path`）、鉴权链（License → 旧集群白名单 → MFA → RBAC）、网关审计。矩阵 B16（默认拒绝）🟡 已在 P5 A1 完成。

---

## 3. P5 收尾（续做：文档、验收、清理、提交）

P5 执行计划 `docs/superpowers/plans/2026-12-26-p5-execution-plan.md` 的 A1–E1 已完成并通过门禁；剩余如下。

### 3.1 任务

| # | 任务 | 内容 | 标准 |
| --- | --- | --- | --- |
| P5-R0 | 环境准备 | 启动 `backend/deploy/docker-compose.yml` 中的 MySQL / Redis / ES / Kafka；启动 13 个服务（`scripts/start-all.sh`）；管理员登录；用 Agent 方式导入 OrbStack 并等到 `Ready`。【已定 Q1】 | 集群列表出现 OrbStack，Agent `Connected`，`kubectl` 可见 `kcloude-system` |
| P5-R1 | E2 文档 | `.env.example` 补 `OBSERVABILITY_CHART_BASE_URL`、`LOGGING_KAFKA_BROKERS`、`ALERTMANAGER_POLL_INTERVAL`、`SMS_WEBHOOK_URL`，删除 `KCLOUDE_ALERT_TOPIC` 与「告警规则自动评估」注释；更新 `backend/README.md`、`scripts/README.md`；`RANCHER_BUSINESS_ALIGNMENT_PLAN.md` 增加「8.0 当前实施进度」；矩阵更新 B16、D26、E14、H01–H12（H04/H05/H07/H11 由 different 改为「代码对齐、待验收」） | 四个变量有说明与默认值；矩阵与代码一致 |
| P5-R2 | Monitoring 升级到新 values | 现有 release 是旧一轮安装，不含 prometheus-adapter 与 Grafana `root_url`。调用 `stacks/install` 做一次升级 | `custom.metrics.k8s.io` 可用（APService Ready；`metrics.k8s.io` / `kubectl top` 由集群自身 metrics-server 提供，不属于 Rancher Monitoring）；Grafana `root_url` 指向网关 |
| P5-R3 | F2 真实验收 | 逐条执行并记录（命令/接口、期望、实际）：①安装/升级/卸载 Monitoring、Logging、alerting-drivers，状态与集群一致；②管理员全量指标，Project 受限用户只见 Project 内数据、集群级指标为 `null` + 原因，越权 403；③告警链路：建规则 → 触发 → Alertmanager → 告警事件 → Receiver（集群内 webhook 接收器 / 邮件接收器）→ Silence 生效 → 恢复只记一次；④日志链路：测试 Pod 日志进日志中心，按集群/Pod/关键字/时间检索，停 ES 回退 MySQL；⑤非告警类平台通知真实发送，未配置渠道返回明确错误，审计无明文密钥；⑥卸载后命名空间保留、用户 CR 与 CRD 保留、Kcloude 自建对象已清；`remove-crds` 只删清单内 CRD；⑦Grafana 可打开；cluster-member 可读监控；非 cluster-owner 不能安装/卸载 | 9 条全部有记录；失败项必须修到通过或如实标注 |
| P5-R4 | F3 清理 | 卸载行为复验后重新安装 Monitoring 并保留（已定 Q2：P6 的 CIS 失败告警与 P10 依赖它）；卸载 Logging、alerting-drivers；删除 `p5-obs-test` 及验收期间创建的辅助接收器 | 集群里只剩 Rancher 系统命名空间、Monitoring 组件与 `kcloude-system` |
| P5-R5 | 门禁 → 提交 → 汇报 → 暂停 | 三项门禁；提交信息 `feat(observability): P5 告警/通知统一 Alertmanager、卸载安全、RBAC 与 Grafana 入口` | `计划.md` §13 节奏 |

### 3.2 边界

- 需要真实凭据的渠道（短信、企业微信、钉钉、真实 Slack/PagerDuty）：只做代码 + 单测，界面标【未验收】。
- 外部 Prometheus（`PROMETHEUS_URL`）：只在未安装 Monitoring 时回退。
- 旧表 `observability_alert_rules`：已有库不会自动删除，文档注明手工 `DROP`（决策：不迁移、直接废弃）。
- 验收用资源统一前缀 `p5-`，不碰 `kube-system` 与平台系统命名空间。

---

## 4. P4b 应用 / GitOps 收尾与独有功能改造

目标：处置表第 1–3 行落地；Fleet、Helm、Catalog 与 Rancher 复核补差；D26 验收。对应矩阵 G01–G09、F13、D26。

### 4.1 自有 GitOps 下线（处置表 1，G04）

| 项 | 处置 |
| --- | --- |
| 后端 | 删除 `kcloude-delivery/cmd/server/gitops.go`、`gitops_loop.go`、`main.go` 中 `gitops-apps` 资源与 `diff/sync/rollback` 动作；`k8s.go` 的 `fieldText` 被 releases 共用，只删 gitops 专用函数 |
| 数据 | 表 `delivery_gitops_apps` 从 `gen-seed.mjs` 与 `01_schema.sql` 移除；已有库手工 `DROP`（不迁移） |
| RBAC | 删除别名 `gitops-apps → gitrepos`（`permission.go:43`）与内置规则中的 `"gitops"`；**保留** Fleet API 组的 `gitrepos` 规则（`builtin.go:164,178,196`） |
| 网关 | `developerWritePrefixes` 去掉 `/api/delivery/`（releases 交给 RBAC） |
| 前端 | 删除 `delivery.jsx` 的 `GitOps` 组件、路由 `/delivery/gitops`、菜单「Kcloude GitOps（自有）」 |
| 其他 | `invalidateResourceCache` 表清单去掉该表；`knownAPIModules` 保留 `delivery` |

**标准**：`grep -ri "gitops" kcloude-*/ kcloude-web/src backend/deploy` 只剩 Fleet 相关或文档；`POST /api/delivery/gitops-apps` 返回 404；Fleet 页面可用且不受影响。
**边界**：本地 Git 仓库支持无法映射到 Fleet，随引擎一起下线（已确认）。

### 4.2 发布管理改用工作负载接口（处置表 2，G05）

对外接口不变，改的是内部实现；工作负载服务新增 3 个内部接口供 delivery 调用。

| 接口 | 权限 | 请求 → 响应 | 逻辑 | 标准 | 边界 / 依据 |
| --- | --- | --- | --- | --- | --- |
| `POST /internal/workload/deployments/:cluster/:ns/:name/rollback` | 内部头 + 透传调用者身份；调用者需在该命名空间有 `workloads-manage` | `{revision, container?}` → `{revision, image, updatedAt}` | ①读 Deployment 历史，校验 revision 存在；②把该 revision 的 `spec.template` 写回并 Update（等价 `kubectl rollout undo --to-revision`）；③返回新 revision | K8s 中生成新 revision 且模板等于目标 revision；不写 MySQL 假状态 | 同时完成 E01「回滚到指定版本」（对外动作 `deployments/:id/rollback` 接受 `revision`，缺省为上一版） |
| `POST /internal/workload/deployments/:cluster/:ns/:name/pause` | 同上 | `{paused: bool}` → `{paused}` | 翻转 `spec.paused` 并 Update；重复设置幂等 | `kubectl get deploy -o jsonpath='{.spec.paused}'` 与请求一致；暂停期间控制器不滚动 | 同时完成 E01 的暂停/恢复（对外动作 `pause` / `resume`） |
| `POST /internal/workload/deployments/:cluster/:ns/:name/image` | 同上 | `{image, container?}` → `{image}` | 改指定容器镜像并 Update | 镜像真实写入 | 替代 `releaseBeforeCreate` 里直接改镜像的代码 |
| `POST /api/delivery/releases/:id/rollback` | `releases update`，项目作用域 | — → 发布记录 | ①校验调用者对目标集群/命名空间的 `workloads-manage`；②调内部 rollback，`revision` = 发布单记录的 revision；③写 `rollbackAt/rollbackBy`；④审计 | 回滚失败 → 5xx + 原因，**不写** `rollbackAt` | `release_loop.go` 保持只读同步 |
| `POST /api/delivery/releases/:id/pause` | 同上 | `{paused}` | 调内部 pause；写 `pausedAt` | 同上 | — |
| `POST /api/delivery/releases` | `releases create` | 同现有 | 镜像更新改调内部 image | — | 发布台账表与页面保留；旧记录按「不迁移、直接废弃」清空 |

### 4.3 HPA 本地评估下线与原生 HPA 补齐（处置表 3，F13）

| 项 | 处置 |
| --- | --- |
| 删除 | `evaluate` 动作、`evaluateHPA`、`evaluateAllHPAs`、`hpaAutoEvaluateLoop`、`collectHPAMetric`、`applyHPAScale`、`HPA_EVAL_INTERVAL`；`metrics` 策略字段与 `evaluatedAt/current/status/lastScale*` 不再读写；前端「立即评估」与创建后自动评估 |
| 保留 | 表 `config_hpas` 作为原生 HPA 的同步与 CRUD（一表两用，不能整表删）；Agent 的 HPA informer |
| 补齐 | `POST/PUT /api/config/hpas` 请求体支持完整 `autoscaling/v2` spec：`metrics[]`（`Resource`、`ContainerResource`、`Pods`、`Object`、`External`）与 `behavior`（`scaleUp/scaleDown` 的 `stabilizationWindowSeconds`、`policies[]`、`selectPolicy`）；K8s 为最终校验边界 |
| 校验 | 至少一个 metric → 否则 400；`Resource` 需 `resource` + `target.averageUtilization\|averageValue`；`Pods/Object/External` 需 `query`；只接受 `autoscaling/v2` |

**标准**：平台不再写任何 Deployment 的 `spec.replicas`；`kubectl get hpa -o yaml` 与平台记录一致；HPA 的伸缩完全由 K8s 评估；无 metrics 的创建请求 400。
**验收**：OrbStack 上创建带 CPU 利用率与自定义指标的 HPA（CPU 利用率需 metrics.k8s.io，由集群自身 metrics-server 提供；自定义指标走 P5 安装的 prometheus-adapter 的 `custom.metrics.k8s.io`）。

### 4.4 Fleet 补齐（G03、G09）

| 接口 | 权限 | 请求 → 响应 | 逻辑 | 标准 | 边界 / 依据 |
| --- | --- | --- | --- | --- | --- |
| `POST/PUT /api/fleet/git-repos` | workspace 内 `gitrepos create/update` | 对齐 Fleet v0.12.0 `GitRepoSpec`：`repo`、`branch`、`revision`、`paths[]`、`targets[]`、`clientSecretName`、`helmSecretName`、`helmSecretNameForPaths`、`helmRepoURLRegex`、`caBundle`、`insecureSkipTLSVerify`、`paused`、`disablePolling`、`pollingInterval`、`serviceAccount`、`targetNamespace`、`keepResources`、`deleteNamespace`、`correctDrift{enabled,force,keepFailHistory}`、`imageSyncInterval`、`imageScanCommit`、`ociRegistry{reference,authSecretName,basicHTTP,insecureSkipTLS}`；Helm / Kustomize 选项按 path 或 target 放在 `BundleDeploymentOptions`（`helm{…}`、`kustomize.dir`）→ CR | 原样映射到 `fleet.cattle.io/v1alpha1 GitRepo` spec；`caBundle`/凭据落 Secret；不在 spec 中的字段 400 | 字段与实际安装的 fleet-crd schema 一致 | Fleet v0.12.0 `pkg/apis/fleet.cattle.io/v1alpha1/gitrepo_types.go:52-140`；rancher-charts release-v2.11 的 Fleet 到 0.12.21，补丁版可能新增字段。**v0.12 没有顶层字段** `schedule`、`helm`、`kustomize`、`ociStorage`、`namespace`、`deleteAfter` |
| `POST .../git-repos/:ns/:name/pause` / `resume` | `gitrepos update` | — | 置 `spec.paused = true/false`；Fleet 由此把 Bundle / BundleDeployment 一并置为 paused，agent 停止部署与漂移检测 | GitRepo 状态不再推进 / 恢复 | 现有实现已用 `spec.paused` |
| `POST .../git-repos/:ns/:name/sync` | `gitrepos update` | — | 递增 **`spec.forceSyncGeneration`**（不是注解；`fleet.cattle.io/force-sync-generation` 只是 GitJob 上的标签）。Fleet 发现 spec ≠ `status.updateGeneration` 时新建 GitJob，并删除仍在运行的旧 GitJob | 立即重新拉取并部署到全部目标 | 现有实现已是 spec 字段（`fleet_resources.go:333-347`）；幂等：重复点击只多一次同步 |
| `GET .../git-repos/:ns/:name/logs` | `gitrepos get` | — → 日志行 | 读 gitjob Pod 日志（以调用者身份） | 与 `kubectl logs` 一致 | 新增 |
| `GET .../git-repos/:ns/:name/resources` | `gitrepos get` | — → `status.resources[]`（`apiVersion, kind, type, id, namespace, name, state, error, transitioning, message, incompleteState, perClusterState{ready, waitApplied, pending, modified, orphaned, missing, unknown, notReady}`）+ `resourceCounts` | 读 CR 状态 | 与 CR 一致；状态按 `ErrApplied > WaitApplied > Modified > OutOfSync > Pending > NotReady > Ready` 取最高 | 新增；逐资源明细在 **GitRepo** 的状态里 |
| `POST .../bundle-deployments/:ns/:name/force-sync` | `bundledeployments update` | — | 写 `spec.options.forceSyncGeneration`（> 0 且 ≠ `status.syncGeneration` 时 agent 重新部署） | 该集群立即重新部署，不影响同仓库的其它部署 | Rancher UI 没有单集群强制动作（该值由 GitRepo 经 Bundle 下发到全部 BundleDeployment）；Kcloude 这一个按需动作作为自有便利保留 |
| `POST .../bundle-deployments/:ns/:name/correct-drift` | `bundledeployments update` | `{enabled, force?, keepFailHistory?}` → `{gitRepo}` | 改父 GitRepo 的 `spec.correctDrift`，响应明确指出影响范围是整个 GitRepo。语义：`enabled` → `status.modifiedStatus` 非空时 agent 对当前版本做 Helm rollback 纠偏；`force` → 纠偏与升级带 `--force`（资源可能被重建）；`keepFailHistory` → 保留失败的 rollback 版本 | 响应带 `affects: gitRepo:<ns>/<name>` | 保留，语义说清楚 |
| `GET .../bundle-deployments/:ns/:name/resources` | `bundledeployments get` | — → `status.modifiedStatus[]`（`kind, apiVersion, namespace, name, missing, exist, delete, patch`）、`nonReadyStatus[]`、`resourceCounts`、`ready`、`nonModified`、`syncGeneration` | 读 CR 状态 | 与 CR 一致 | 新增；BundleDeployment 的 `resources[]` 只有元数据（kind / apiVersion / namespace / name / createdAt） |
| `POST /internal/fleet/register-cluster`（内部） | 内部头 | `{cluster, workspace}` | 集群接入成功后自动注册（见下） | — | 替代只能手工 `POST /api/fleet/clusters` |
| `POST /api/fleet/clusters`（保留手工） | workspace `clusters create` + 集群 `cluster-owner` | `{cluster, workspace}` | 新增跨 workspace 去重：遍历所有 workspace 的 Fleet Cluster，同一 `clusterId` 已存在 → 409 | — | 验收：第二次注册被拒 |

**集群 ↔ workspace 归属（G09）**

- `cluster_clusters.data` 新增 `fleetWorkspaceName`；导入/创建集群时写入，缺省取设置 `fleet-default-workspace-name`（默认 `fleet-default`，与 Rancher 一致）。
- Agent 首次连接成功 → cluster 服务调用 `POST /internal/fleet/register-cluster`；Fleet 未安装 → 记录待注册状态，Fleet 安装完成后补注册（412 不能静默）。
- Agent-only 集群（无明文 kubeconfig）：经隧道在目标集群 `kcloude-system` 创建 ServiceAccount `kcloude-fleet-target` + `cluster-admin` ClusterRoleBinding + TokenRequest，组装 kubeconfig 存入 workspace 的 Secret。权限要求 `cluster-owner`，写审计。若集群限制 TokenRequest 的最长有效期，平台周期续期并更新 Secret（验收覆盖一次续期）。
- 改 workspace：`POST /api/cluster/clusters/:id/fleetWorkspace {workspace}`，受 Feature `provisioningv2-fleet-workspace-back-population` 控制（Rancher 默认关闭；关闭时返回 400 并提示）。
- 集群删除 → fleet 服务的 `ClusterCleanup` 钩子删除对应 Fleet Cluster CR 与 Secret（见 4.6）。
- 管理集群自身强制归属 `fleet-local`（Kcloude 已保留该 workspace，非 admin 不可写）；Feature `provisioningv2-fleet-workspace-back-population` 开启时，注解 `provisioning.cattle.io/fleet-workspace-name` 优先于记录字段。

**Fleet 资源模型对齐（依据 Fleet v0.12.0 类型）**

- ClusterGroup 只有 `selector`（`LabelSelector`：`matchLabels` / `matchExpressions`）；Fleet Cluster 字段：`clientID`、`kubeConfigSecret`、`kubeConfigSecretNamespace`、`redeployAgentGeneration`、`agentEnvVars`、`agentNamespace`、`privateRepoURL`、`templateValues`、`agentTolerations`、`agentAffinity`、`agentResources`、`hostNetwork`；注册时打集群名标签（Rancher 用 `management.cattle.io/cluster-name` / `-display-name`，Kcloude 用等价标签）。
- GitRepo 删除：finalizer 先清 Bundle；`keepResources` 保留已部署资源；只有 `deleteNamespace` 才删除目标命名空间。前端表单补这两个字段。
- Workspace 角色规则逐项对齐：`fleetworkspace-admin` = gitrepos、bundles、clusters、clustergroups、clusterregistrationtokens、clusterregistrations、gitreporestrictions 全部 `*`；`fleetworkspace-member` = gitrepos、bundles `*`，其余只读；`fleetworkspace-readonly` = 全部只读。

**标准**：两个真实集群分别注册到 workspace，GitRepo 以 `clusterSelector` 同时部署；同一集群二次注册 409；`force-sync` 后目标集群资源立即更新；暂停期间推 Git 不生效、恢复后生效。
**验收**：OrbStack 新建第二个临时集群（已获准），验收后删除。

### 4.5 Catalog / Helm 补齐（G01、G02、G07、G08）

| 接口 | 权限 | 请求 → 响应 | 逻辑 | 标准 | 边界 / 依据 |
| --- | --- | --- | --- | --- | --- |
| `POST/PUT /api/workload/catalog-repos`；动作 `enable` / `disable` | `catalog-manage`（现有全局角色，对应 Rancher 的 `clustercatalogs-manage`；Rancher 的 `enabled` 是全局开关，没有按集群的仓库权限，`clustercatalogs-*` 角色模板只是残留，不新增） | 新增 `enabled`（nil = 启用）、`refreshInterval`（秒，≤ 0 取默认：HTTP / Git 3600、OCI 86400）、`exponentialBackOffValues{minWait,maxWait,maxRetries}`、`serviceAccount`、`disableSameOriginCheck` | 停用的仓库不下载、不出现在安装向导；`enable` / `disable` 对应 Rancher 的 `enableClusterRepo` / `disableClusterRepo` | 启停真实生效；有审计 | **v2.11.0 没有独立的集群级 `Repo` 类型或 CRD**，只有全局 `ClusterRepo`（`pkg/crds/yaml/generated/catalog.cattle.io_clusterrepos.yaml`；steve 与 dashboard 里的 `Repo` 是残留模板）。矩阵 G01「增加集群级 Repo」据此修正【已定 Q14】 |
| 定时刷新（无接口） | — | — | 后台按 `refreshInterval` 刷新：spec 变更立即重拉；失败退避（非 OCI 默认 min 5 分钟 / max 20 分钟 / 3 次；OCI 的 401 / 403 / 404 停止重试直到 spec 变化，429 指数退避）；状态带 `numberOfRetries`、`nextRetryAt`，条件 `Downloaded` / `OCIDownloaded` | 远端下线后显示退避状态，不会每轮都失败；恢复后自动续上 | Rancher `pkg/controllers/dashboard/helm/repo.go:36-44,108-111,414-424`、`repo_oci.go` |
| 启动 seed（无接口） | — | — | `kcloude-workload` 启动时幂等创建 `rancher-charts`、`rancher-partner-charts`（P8 启用后按 Rancher 再加 `rancher-rke2-charts`，受 Feature `rke2` 控制）；地址 = 设置的根地址 + 仓库名去掉 `rancher-` 前缀（默认 `https://git.rancher.io/rancher-charts`、`.../rancher-partner-charts`）；分支 `release-v2.11` / `main` / `main`；不存在则创建，地址或分支变化则更新；刷新失败只记状态，不阻断启动 | 每次启动后记录存在且地址正确 | `pkg/data/dashboard/repo.go:23-88`；设置键 `chart-default-url/branch`、`partner-chart-default-url/branch`、`rke2-chart-default-url/branch` |
| `POST /api/workload/helm-apps/:id/install`、`upgrade` | 同现有 | install：`charts[]{chartName, version, releaseName, description, values, annotations}` + `timeout, wait, noHooks, disableOpenAPIValidation, namespace, projectId`；upgrade：每个 chart 另有 `force, resetValues`，动作级另有 `takeOwnership, historyMax(默认 5), install, cleanupOnFail` | ①解析 chart；②命名空间自动创建：**以调用者身份尝试创建，失败忽略**；给出 `projectId` 则写 `field.cattle.io/projectId` 注解，随后等待 Project 条件 `InitialRolesPopulated` 最多 30 秒，超时报错；③单 chart 用 `helm install`（`releaseName` 为空则自动生成名），多 chart 按数组顺序逐个 `helm upgrade --install`（CRD chart 在前），失败即停并报告已完成项；④每次安装 / 升级打标签 `catalog.cattle.io/cluster-repo-name=<repo>`，`annotations` 注入 Chart.yaml；⑤`timeout` 不设服务端默认（用 Helm 自身默认）；⑥操作以调用者身份 impersonation；⑦写 `helm-operations` | 选项真实生效（`wait=false` 不等待、`historyMax` 反映在 release 历史条数、upgrade 恒「不存在则安装」） | upgrade 的 `install` 被 Rancher **强制为 true，请求值被忽略**（`pkg/catalogv2/helmop/operation.go:444-447`）；`force / takeOwnership / historyMax / cleanupOnFail / resetValues` 只在 upgrade 有；Rancher API 没有 `skipCRDs`、`reuseValues`、`waitForJobs`。kustomize 后处理器只服务于迁移旧版应用（注解 `apps.cattle.io/migrated`），Kcloude 无此场景，不纳入。请求结构见 `pkg/api/steve/catalog/types/rest.go:28-95` |
| `POST /api/workload/helm-apps/:id/uninstall` | 同现有 | 新增 `dryRun, keepHistory, noHooks, timeout, description` | 只卸主 chart 的 release；多 chart 应用卸载时 CRD chart 保留（与 Rancher 一致） | `dryRun` 不产生任何变更 | — |
| `POST /api/workload/helm-apps/:id/rollback` | 同现有 | `{revision}` | **改为按 Rancher 方式**：读取该 revision 的 chart 版本与用户 values，执行 upgrade；不再调用 Helm 原生 rollback | 结果状态等于目标 revision；生成新 revision | Rancher 无独立 rollback 动作 |
| `GET /api/workload/helm-apps?projectId=` | 项目作用域 | — | 按命名空间归属 Project 过滤 | — | G08 Project 视图 |
| `GET /api/workload/helm-operations/:id/logs` | 同现有 | — | 保留数据库日志行（Kcloude 进程内执行的等价表达，Rancher 为操作 Pod 日志流） | — | 差异写入矩阵 |

**标准**：16 项缺失选项全部可用并有单测；停用的仓库不出现在安装向导；远端下线后仓库进入退避状态；受限用户越权安装 403 或被下游 RBAC 拒绝。

### 4.6 集群删除清理（D26）

| 接口 | 逻辑 | 标准 |
| --- | --- | --- |
| fleet 服务 `ClusterCleanup` 钩子（挂在 `fleet-settings` 之外的集群级占位资源上） | 按被删集群的 `clusterId` 找到所有 workspace 中的 Fleet Cluster CR 与 `kcloude-fleet-target-*` Secret 并删除；下游不可达时记录待清理任务，由 reconcile 补删（沿用 P2 的 `security_rbac_cleanup_tasks` 模式） | 删除已注册到 Fleet 的集群后，workspace 内无残留 CR / Secret；Fleet 未安装时钩子直接返回成功 |

### 4.7 P4b 下线与变更清单（文档必须列出）

表：`delivery_gitops_apps`（删）。接口：`/api/delivery/gitops-apps*` 及 3 个动作（删）、`/api/config/hpas/:id/evaluate`（删）。页面/菜单：`/delivery/gitops`。RBAC：别名 `gitops-apps`、`developerWritePrefixes` 中的 `/api/delivery/`。环境变量：`GITOPS_*`、`HPA_EVAL_INTERVAL`（从 `.env.example` 移除）。种子：`gen-seed.mjs` 去掉 gitops 相关。

### 4.8 P4b 验收清单

1. 旧入口全部消失、无残留路由；`go build`/`test`/前端构建通过。
2. 发布单回滚 / 暂停后 K8s 中 Deployment 真实变化；台账状态由只读同步得出。
3. HPA：平台不再改副本数；完整指标与 `behavior` 真实写入。
4. Fleet：双集群注册、去重 409、`force-sync`、暂停/恢复、correct-drift 影响范围提示、Agent-only 集群自动注册。
5. Helm：仓库启停与定时刷新退避、16 项选项、Project + 自动建 Namespace、多 chart、rollback 新语义、Project 视图。
6. 删除集群后 Fleet 侧无残留。
7. 权限矩阵相关项通过。

### 4.9 P4b 实施记录（2026-12-28）

- 4.1：删除 `delivery_gitops_apps` 资源/动作/循环/前端/菜单/RBAC 别名与 `developerWritePrefixes` 中的 `/api/delivery/`；`gen-seed.mjs` 与 `01_schema.sql` 移除该表。
- 4.2：`workload` 新增内部 rollback/pause/image 接口；`delivery` 发布单记录 `deploymentRevision`，回滚/暂停/创建镜像更新改走内部接口；暂停请求显式 `{paused}`。
- 4.3：删除 HPA 本地评估与 `HPA_EVAL_INTERVAL`；`config` 支持完整 `autoscaling/v2` 指标与 `behavior`；前端改为原生 HPA 表单。
- 4.4：Fleet GitRepo 字段白名单/校验、logs/resources、BundleDeployment force-sync/resources、correct-drift 影响范围提示；集群 `fleetWorkspaceName`、Agent `apiServerURL/caData`、自动注册/去重/Agent-only TokenRequest 续期/workspace 迁移；前端补齐。
- 4.5：Catalog 启停/定时刷新/退避/默认仓库 seed；Helm 16 项选项、多 chart、Project 命名空间绑定与条件等待、Project 视图；auth Project 内部接口。
- 4.6：Fleet `InternalOnly` 占位资源 + `ClusterCleanup` 钩子 + `fleet_cleanup_tasks` 表与 reconcile。
- 新增环境变量：`FLEET_TARGET_TOKEN_TTL`、`FLEET_TARGET_TOKEN_RENEW_BEFORE`、`FLEET_TARGET_TOKEN_RENEW_INTERVAL`；删除 `GITOPS_SYNC_INTERVAL`、`GITOPS_ALLOW_LOCAL`、`HPA_EVAL_INTERVAL`。
- 单测：新增 Catalog 启停/退避/到期、Fleet 字段校验/去重/清理/错误码/Token 配置、Helm 多 chart/自动 Release 名等覆盖；质量门禁通过。
- 验收（2026-12-28，OrbStack 真实环境）：旧 GitOps/HPA evaluate 入口 404；发布单回滚/暂停/恢复与 Deployment revision 一致；CPU 与自定义指标 HPA `ScalingActive=True`；Fleet 双集群注册/409/force-sync/暂停恢复/correct-drift/Agent-only 自动注册/TokenRequest 续期/删除清理/不可达任务落库补删全部通过；Helm 仓库启停/退避恢复、16 项选项、多 chart、rollback 新语义、Project + 自动建 Namespace、Project 视图通过；权限矩阵通过。补充验收：Catalog 定时刷新自动到期（`lastSyncAt` 19:38:59 → 19:40:14）、Helm upgrade 不存在 release 自动安装、Agent-only 空状态重试补注册均实测通过。Agent-only 注册异常根因已定位为 `updateClusterRecordByName` 非事务读改写与心跳事务并发丢失更新，已将 `updateClusterRecordByName`、`registerAgent`、`resetClusterRegistration` 全部改为 `FOR UPDATE` 事务，并增加先落 Pending、成功重试、空状态重试与 Fleet 回调错误日志；新增已有库迁移脚本 `backend/deploy/mysql/migrations/20261228_p4b.sql`，fleet 启动幂等补建 `fleet_cleanup_tasks`。临时资源已清理；metrics-server 保留，Fleet 已卸载。用户已确认：告警默认不带 `namespace` 标签保持现状；`cluster-member` 已补齐 `logs`/`logginginstances` 只读权限。

---

## 5. P6 备份、CIS、PSA、证书到期

目标：矩阵 I01–I07、C11、F17、H13，处置表第 6、7 行。服务归属【设计】：平台备份、ClusterScan 放 `kcloude-ops`；PSA 模板与证书到期放 `kcloude-cluster`。

### 5.1 Rancher Backups 等价（I01）—— 模块 `ops`，全局作用域

Rancher 的对象是它自己的 K8s 资源；Kcloude 的等价对象是平台数据（MySQL 业务表、设置、加密密钥材料）。字段语义沿用 Rancher。

| 接口 | 权限 | 请求 → 响应 | 逻辑 | 标准 | 边界 / 依据 |
| --- | --- | --- | --- | --- | --- |
| `POST/GET/PUT/DELETE /api/ops/resource-sets` | GlobalRole `backups-manage`（新增，admin 默认含） | `{name, description, selectors{tables[], excludeTables[], includeSettings, includeKeyMaterial, includeAuthProviders}}` | 内置 `kcloude-full`（全部表 + 设置 + 密钥材料，锁定不可删改） | 自定义集合按选择器导出 | 对应 `ResourceSet.resourceSelectors` |
| `POST/GET/PUT/DELETE /api/ops/platform-backups` | `backups-manage` | `{name, description, schedule(5 段 cron，可空=仅按需), retentionCount(默认 10), storageLocation{s3{endpoint, bucket, region, folder, accessKeySecretName, secretKeySecretName, endpointCA, insecureSkipTLSVerify}}（空=默认本地目录 `BACKUP_DIR`）, encryptionSecretName（空=不加密）, resourceSetName}`；status：`conditions[Ready/Reconciling/Stalled/Uploaded]`、`lastSnapshotTs`、`nextSnapshotAt`、`observedGeneration`、`filename`、`summary`、`size` | 创建/更新只写意图；执行由后台 worker（任务表 `platform_backup_jobs`，不用进程内 map） | 周期备份到点自动产生文件；状态来自真实执行结果 | `backup-restore-operator` `Backup`；`DefaultRetentionCount = 10` |
| `POST /api/ops/platform-backups/:id/runNow` | `backups-manage` | — | 立即执行一次，不改变周期；周期备份执行后重算 `nextSnapshotAt`；同一策略同时只允许一个运行中任务（409） | 新文件出现在存储位置；status 更新 | — |
| `GET /api/ops/platform-backups/:id/files` | `backups-manage get` | — → 文件列表（名、时间、大小、是否加密） | 读本地目录或 S3（按 `<name>-` 前缀） | 与 `ls` / `mc ls` 一致 | — |
| `POST /api/ops/platform-restores` | `backups-manage` | `{backupFilename, storageLocation?, prune(默认 true), deleteTimeoutSeconds, encryptionSecretName?, ignoreErrors}`；status：`conditions[Reconciling/Stalled/Ready]`、`restoreCompletionTs`、`observedGeneration`、`backupSource`、`summary` | 创建即执行一次：①前置校验（文件存在、密钥可解、manifest 版本兼容）；②平台进入维护（网关对非 GET 返回 503）；③`prune=true` 删除备份时间点之后新增的记录；④覆盖写入；⑤失效各服务缓存并重载设置；⑥写条件与审计。PUT 被拒绝（一次性对象），重新恢复需新建 | 恢复后登录、权限、集群列表与备份时一致；失败 → `Stalled` + 原因，维护模式解除 | `Restore`；`prune` 必须二次确认（前端需输入文件名） |
| `GET /api/ops/platform-backups/storage/browse` | `backups-manage` | `?s3…` → 文件列表 | 浏览存储位置，供恢复时选择 | — | — |

**执行逻辑（备份）**：导出所选表为 JSON Lines + `manifest`（平台版本、schema 版本、时间）→ 可选加密（Kcloude 用 AES-256-GCM；Rancher 用 K8s EncryptionConfiguration 的 aescbc / kms，加密能力等价、算法不同） → 写本地 / 上传 S3 → 保留策略：按同名前缀、创建时间保留最新 `retentionCount` 个，删除最旧 → 更新 status → 审计。任何一步失败 → `Stalled`，旧备份不动。

**边界**：不备份集群内 K8s 资源（那是 etcd 快照 / PVC 备份的事）；不跨平台版本恢复（manifest 不兼容直接 `Stalled`）；S3 验收用 MinIO；加密配置引用平台 Secret，密钥不落备份记录。

### 5.2 CIS Benchmark / ClusterScan（I02、H13）+ 巡检、自研扫描并入（I04、I06）—— 模块 `ops`，集群作用域

实现方式【已定 Q3】：安装 `rancher-cis-benchmark` chart 复用 operator（sonobuoy → kube-bench），Kcloude 只管理 `cis.cattle.io` CR；Kcloude 自定义规则由平台执行器执行，产出同一结构报告。

| 接口 | 权限 | 请求 → 响应 | 逻辑 | 标准 | 边界 / 依据 |
| --- | --- | --- | --- | --- | --- |
| `GET/POST/PUT/DELETE /api/ops/cluster-scans` | cluster-owner 的全权限覆盖（Rancher 没有内置 CIS 角色模板，chart 自带的 `cis-admin` 供 operator 使用）；`read-only` 可读 | `{scanProfileName, scheduledScanConfig{cronSchedule, retentionCount, scanAlertRule{alertOnComplete, alertOnFailure}}, scoreWarning}`；status：`display{state,message,error,transitioning}`、`lastRunTimestamp`、`summary{total,pass,fail,skip,warn,notApplicable}`、`conditions`、`nextScanAt`、`observedGeneration` | 映射到 `ClusterScan` CR；未安装 CIS chart → 412 | 非周期扫描创建后立即运行一次；周期扫描按 cron | `cis-operator` `ClusterScan` |
| （没有 `run` 动作） | — | — | Rancher 没有「立即运行」：非周期扫描在创建时跑一次；周期扫描由 operator 在 `nextScanAt` 到点后清空条件重跑（cis-operator `securityscan/scheduledScanHandler.go:32-62`）。Kcloude 的「再次扫描」= 以同一 Profile 新建一个扫描，不另造动作 | 与 Dashboard 一致（只有下载报告动作） | — |
| `POST /api/ops/cluster-scans/:id/downloadLatestReport`、`downloadAllReports` | cluster-owner / `read-only` | — → 文件 | 最新报告原文 / 全部报告 zip | — | Dashboard 的两个动作 |
| `GET/POST/PUT/DELETE /api/ops/scan-profiles` | cluster-owner | `{benchmarkVersion, skipTests[]}` | 映射 `ClusterScanProfile` | — | — |
| `GET /api/ops/scan-benchmarks?cluster=` | `clusterscans get` | — | 列出 Benchmark，按集群 provider / K8s 版本过滤（`clusterProvider`、`min/maxKubernetesVersion`） | — | — |
| `POST /api/ops/scan-benchmarks/custom` | cluster-owner | `{name, provider: kcloude-inspection\|kcloude-security}` | 注册 Kcloude 自定义 Benchmark（巡检 6 项、安全扫描 6 项规则作为内容） | 出现在列表且只对 Kcloude 执行器可见 | 自研规则作为「自定义 Benchmark」 |
| `GET /api/ops/scan-reports?cluster=&scan=`、`GET /:id` | `clusterscans get` | — | `summary`、按节点明细、按检查项明细（id、status、severity、节点） | 与 reportJSON 一致 | `ClusterScanReport` |

**并入与下线**：删除 `/api/ops/inspections*`（含 `run/report`、调度器、表 `ops_inspections`）、`/api/security/checks*` 与 `POST /api/security/scan`（表 `security_checks`）；页面与菜单替换为「集群扫描」；`cleanupAuthCluster` 中 `security_checks` 清理行删除。执行身份由平台身份改为 `ClientsForClusterFromContext`。
**失败告警（H13）**：周期扫描的 `scanAlertRule` 由 cis-operator 生成 PrometheusRule（依赖 Monitoring 已安装，未安装 → 接口返回 412 并说明）；自定义 Benchmark 的失败在 P7 接入用户通知。
**RBAC**：网关 `adminOnlyReadPrefixes` 去掉 `/api/security/checks`；RBAC 特例 `/api/security/scan` 删除；新增 `inspections`、`checks` 别名删除并登记 `clusterscans`、`scanprofiles`、`scanbenchmarks`、`scanreports`。
**验收边界**：OrbStack 不是 k3s/rke2 发行版，标准 CIS Benchmark 可能不匹配；此时用自定义 Benchmark 跑通「创建 → 运行 → 报告 → 保留 → 失败告警」。真实 k3s 已通过 k3d 集群验证 provider 检测与标准 Benchmark 扫描；rke2 未验证。

### 5.3 PSA 配置模板（I03、C11）—— 模块 `cluster`，全局 + 集群

| 接口 | 权限 | 请求 → 响应 | 逻辑 | 标准 | 边界 / 依据 |
| --- | --- | --- | --- | --- | --- |
| `POST/GET/PUT/DELETE /api/cluster/psa-templates` | GlobalRole `settings-manage` | `{name, description, configuration{defaults{enforce, enforceVersion, audit, auditVersion, warn, warnVersion}, exemptions{usernames[], namespaces[], runtimeClasses[]}}}` | 内置 `kcloude-privileged`（全部 privileged）、`kcloude-restricted`（全部 restricted），锁定 | 校验：`defaults` 必填；级别 ∈ {privileged, baseline, restricted}；版本为 `latest` 或 `v1.x`；其余规则实现时按 rancher-webhook `podsecurityadmissionconfigurationtemplate` 核对 | `pod_security_types.go`；webhook `psa` |
| 集群字段 `defaultPodSecurityAdmissionConfigurationTemplateName` | cluster-owner | `PUT /api/cluster/clusters/:id` | 设置集群默认模板；P8 创建集群时可选 | 被引用的模板删除 → 409 | webhook：默认模板不可删 |
| `POST /api/security/project-namespaces/:id/psa` | 动词 `namespaces updatepsa`（cluster-owner / 全局 admin；Rancher 同样要求该动词） | `{enforce, audit, warn, *Version}` | 写 Namespace 标签 `pod-security.kubernetes.io/*`；非 owner → 403 | 标签真实写入；受限模板下违规 Pod 被拒绝并产生审计/告警事件 | `rancher-webhook core/v1/namespace/psalabels.go` |
| 创建 Namespace 时自动打标签 | — | — | 集群有默认模板时，新 Namespace 自动带上该模板的 PSA 标签（含已存在但无标签的命名空间，由 reconcile 补齐） | 与 `managementagent/nslabels` 行为一致 | — |

### 5.4 卷快照备份策略：只对齐流程层（I05）

| 接口 | 变更 | 标准 |
| --- | --- | --- |
| `POST/PUT /api/ops/backups` | `retention` 自由文本 → `retentionCount`（整数，默认 10）；status 增加 `conditions[Ready/Reconciling/Stalled]`、`lastSnapshotTs`、`nextSnapshotAt`、`observedGeneration` | 保留策略按份数执行，有单测 |
| `POST /api/ops/backups/:id/run` | 保持按需执行；任务状态落库（`ops_backup_jobs`），不用进程内 map；同一策略运行中 → 409 | 真实创建 VolumeSnapshot |
| `POST /api/ops/backups/:id/restore` | 参数增加 `batch`（指定批次）、`targetNamespace`；执行身份改为调用者；跨命名空间恢复在目标命名空间创建预置 VolumeSnapshot/VolumeSnapshotContent 并复用源快照句柄 | 恢复是新 PVC（现有语义），成功/失败明确并审计 |

PVC 快照备份本身保留（Rancher 无此对象）。

### 5.5 证书到期检查（I07、F17）—— 模块 `cluster`

| 接口 | 权限 | 请求 → 响应 | 逻辑 | 标准 | 边界 |
| --- | --- | --- | --- | --- | --- |
| `GET /api/cluster/clusters/:id/certificates?namespace=&expiringInDays=` | 集群 `read-only`（需能读 Secret，下游 RBAC 为最终边界） | — → `{namespace, name, commonName, sans[], expiresAt, daysRemaining, algorithm, issuer, selfSigned}[]`，按到期升序 | 实时读取 `kubernetes.io/tls` Secret 并解析证书 | 与 `openssl x509 -enddate` 一致；临期（默认 ≤ 90 天可筛）标记 | 只读；`norman/store/cert` |
| `GET /api/cluster/certificates?expiringInDays=` | 全局 admin | 跨集群聚合 | 并发查询各集群，不可达集群在响应中标明 | — | 新增 |
| 后台巡检 | — | — | 每 6 小时扫描，临期写集群条件 `CertificatesExpiring`；条件状态或消息变化时通过 `SVC_SYSTEM` 的 `/internal/notify` 发送到系统通知渠道，相同条件不重复通知 | 条件可查；webhook 收到通知且重复巡检不重复发送 | `management/certsexpiration` |

### 5.6 P6 验收清单

1. MinIO（Docker）：创建平台备份 → 文件上传 → 保留策略删旧 → 恢复（含一次 `prune=true`，二次确认生效）→ 恢复后平台可用；S3 不可达时 `Stalled` + 原因。
2. OrbStack：安装 CIS chart → 创建扫描 → 报告展示 → 周期 + 保留 → 失败告警规则生成；自定义 Benchmark（巡检、安全扫描）跑通。
3. PSA：restricted 模板 → 违规 Pod 被拦截；非 owner 改标签 403；默认模板被引用时删除 409。
4. 证书：创建一张 10 天后到期的自签证书，列表出现并标记临期。
5. 旧入口（巡检、安全检查）消失。

### 5.7 P6 实施与验收记录（2026-12-28）

**实现**：平台备份（`resource-sets`、`platform-backups`、`platform-restores`、本地/S3 存储、AES-256-GCM 加密、保留份数、任务表 worker、恢复维护模式 503）；CIS（`scan-profiles`、`cluster-scans`、`scan-reports`、`scan-benchmarks`、Helm 安装 `rancher-cis-benchmark`、标准 CR 同步、自定义 `kcloude-inspection`/`kcloude-security` 执行器、报告下载、失败告警）；PSA（模板 CRUD、内置 `kcloude-privileged`/`kcloude-restricted`、集群默认模板、Namespace 标签动作、自动补齐与 reconcile）；证书到期（集群/全局列表、6 小时巡检写 `CertificatesExpiring` 条件、条件变化时经 `SVC_SYSTEM` `/internal/notify` 发送用户通知）；卷备份（`retentionCount`、`ops_backup_jobs`、`batch`/`targetNamespace`、跨命名空间预置快照恢复）；旧入口 `/api/security/checks`、`/api/security/scan`、`/api/ops/inspections` 与旧表 `security_checks`/`ops_inspections` 下线。新增迁移 `backend/deploy/mysql/migrations/20261228_p6.sql`。

**验收证据（OrbStack + 真实 MinIO + k3d/k3s + CSI hostpath）**：
- 平台备份（真实 MinIO）：用 Go 源码构建 MinIO 服务（`127.0.0.1:19000`，bucket `kcloude-backups`）；策略 `p6-minio` 使用 S3 endpoint、凭据 Secret 与加密 Secret，备份 `Ready` 并生成加密文件 `p6-minio-20261228T151105Z.json.enc`（343B）；`retentionCount=2` 后 MinIO 仅保留最新 2 份；从 MinIO 恢复 `Ready`，探针表 `p6_restore_probe` 恢复为备份前值 `minio-before`。本地加密备份、`runNow` 重复调用 409、`files`/`storage/browse` 一致、恢复维护期间非 GET 503、S3 不可达 `Stalled` 等原有验收继续通过。
- 全量备份恢复：策略 `p6-full-restore` 使用内置 `kcloude-full`（本地、`retentionCount=1`），备份 `Ready`，文件 110,094,460 字节，58 表 / 49,089 行；将探针表改为 `full-after` 后创建恢复 `p6-full-restore-run`（`prune=true`），恢复 `Ready`，summary `{prune:true, rows:49089, skipped:[], tables:58}`，探针恢复为 `minio-before`，`/api/cluster/clusters` 返回 docker-desktop/orbstack/p6-k3s 均 Healthy。恢复完成后 API 缓存曾短暂显示 Reconciling，随后为 Ready。
- CIS（真实 k3s）：k3d 5.9.0 创建 `p6-k3s`（`rancher/k3s:v1.32.5-k3s1`），导入 kubeconfig 并安装 CIS chart；operator 日志显示 `ClusterProvider detected k3s`、`KubernetesVersion detected v1.32.5+k3s1`；创建 profile `p6-k3s-profile`（`k3s-cis-1.11`）与扫描 `p6-k3s-scan`，扫描完成 `total=132, pass=0, fail=132`，生成报告 `scan-report-p6-k3s-scan-p6-k3s-profile-ccrbx` 并同步到 `cluster-scans?cluster=p6-k3s` 与 `scan-reports?cluster=p6-k3s`。OrbStack 上的标准 `cis-1.11` 扫描（133 项，pass 2 / fail 130 / warn 1）、周期/保留/告警、自定义 Benchmark 与报告下载继续通过。
- 卷快照（真实 VolumeSnapshot）：OrbStack 安装 external-snapshotter v8.2.0（snapshot-controller）与 csi-driver-host-path v1.18.0，创建 StorageClass `csi-hostpath-sc` 与默认 VolumeSnapshotClass `csi-hostpath-snapclass`；策略 `p6-vol-real` 执行成功，VolumeSnapshot `p6-vol-test/bk-p6-vol-pvc-f1e4195a-1798470087` Ready。首次跨命名空间恢复因目标 PVC 引用源命名空间快照失败；修复 `kcloude-ops/cmd/server/backup.go`，在目标命名空间创建预置 VolumeSnapshot + VolumeSnapshotContent（`deletionPolicy=Retain`，复用源 `snapshotHandle`/driver/class）后，恢复成功：目标快照 Ready、PVC `p6-vol-restore/p6-vol-pvc-c550de99-r-1798470087` Bound，Pod 读取文件内容为 `p6`。
- 证书到期通知：配置本地 Webhook 通知渠道，创建 10 天后到期 TLS Secret `default/p6-expiring-tls-2`；重启 cluster 服务后首次巡检写入 `CertificatesExpiring=True`（消息含 `default/p6-expiring-tls-2(9天)`），Webhook 收到 `title=集群证书即将到期`、`message=发现 1 张 90 天内到期的证书: default/p6-expiring-tls-2(9天)`；再次重启触发相同巡检，Webhook 未重复收到通知。证书列表、`daysRemaining=9` 与条件查询继续通过。
- PSA：创建 `p6-restricted` 并设为集群默认后，新/已有命名空间自动补齐 restricted 标签；restricted 命名空间创建特权 Pod 被 K8s 拒绝；非 owner 用户调用 PSA 动作 403；被集群引用的模板删除 409；内置模板删除 400；手工标签不会被 reconcile 覆盖；系统命名空间（`kube-*`、`cattle-*`、`cis-*`、`kcloude-*`、`security-scan`）不自动打标签。
- 旧入口：`/api/security/checks`、`/api/security/scan`、`/api/ops/inspections` 均 404；迁移后 `security_checks`/`ops_inspections` 已删除。
- 验收期间修复：Helm history `release: not found` 处理、`kcloude-full` 选择器未包含全部表、PSA 默认模板误覆盖系统命名空间与手工标签、证书首次巡检启动竞态重试、CIS 报告保留同步删除旧记录、CIS 412 前置校验与 chart 告警开关、CRUD 412 错误映射、跨命名空间 VolumeSnapshot 恢复、证书到期通知去重。
- 清理：验收后已删除 OrbStack 测试命名空间/Pod/PVC/VolumeSnapshot/VolumeSnapshotContent、测试 Secret、k3d 集群与 Kcloude 集群记录、测试备份策略/恢复记录/任务/ResourceSet/探针表、MinIO 数据与进程、OrbStack 上的 CIS chart 与 CSI/snapshot-controller 组件及节点 workaround 标签，并移除临时文件；OrbStack 原有 Monitoring CRD 与集群保留。

**环境限制 / 残余说明**：
- MinIO 镜像源返回 403，真实 MinIO 通过 Go 源码构建二进制运行验证；S3 兼容接口验收通过。
- 真实 k3s 通过 k3d 验证；真实 rke2 未验证。k3s 标准扫描 132 项全部 fail，报告结构与同步链路正常，但未逐项分析 kube-bench 失败原因。
- OrbStack 本身未提供 VolumeSnapshot CRD，真实快照通过安装 external-snapshotter 与 csi-driver-host-path 验证；测试组件已卸载。
- 证书到期通知已通过本地 Webhook 渠道验证；短信、邮件、企业微信、钉钉、Slack、PagerDuty 等外部渠道仍需真实凭据后验证。

---

## 6. P8 集群供给（RKE2 / K3s）—— 方向已定（Q6），编码前再出编码级设计

对应矩阵 L01–L20、I09、B09（Cluster 创建者 owner）。`计划.md` 要求 P8 先出设计稿，以下是设计稿的决策点与接口面，确认项见 §12。

### 6.1 设计决策（已按 Q6 定稿）

| 决策点 | 方案 | 说明 |
| --- | --- | --- |
| 服务归属 | 新增 `kcloude-provisioning`（端口 9013，模块 `provisioning`） | 集群记录仍在 `kcloude-cluster`（`importMode=provisioned`），供给专属表与控制器在新服务；两服务通过内部 HTTP 接口交互 |
| 节点侧 bootstrap | `kcloude-agent` 增加「节点引导模式」：节点上以 systemd 运行同一个二进制，用引导 Token 经现有 WebSocket 隧道接入，接收并执行节点 Plan（安装 k3s/rke2、写配置、加入集群、应用附加清单），上报状态 | 对应 Rancher 的 system-agent + `plan.cattle.io` Plan；复用现有隧道协议 |
| 云节点驱动 | 内置驱动直接链接 Rancher 同源的机器驱动库（`rancher/machine` 各 driver 包），逐个标注验收状态；动态驱动按 URL 下载可执行文件（同 Rancher） | 无真实云环境：代码 + 单测 +【未验收】 |
| 集群模型 | `cluster_clusters.data` 增加 `spec`（见 6.2）与 Rancher 全集条件（`Provisioned`、`Updated`、`Waiting`、`Upgraded`、`CertsGenerated`、`ETCD`、`PreBootstrapped`、`AgentDeployed`、`PullingImages`、`SystemUpgradeControllerDeployed`、`DefaultProjectCreated`、`SystemProjectCreated` 等） | 保留现有 `Ready`、`AgentConnected`、`Upgraded` |
| KDM | `k3s`/`rke2` 版本、系统组件版本、驱动定义；地址可配、缓存、刷新间隔 1440 分钟、离线兜底内置快照 | 设置 `rke-metadata-config`、`kdm-branch`（P7 落设置） |
| 嵌入 CAPI（L21） | 不纳入 | 用 Kcloude 自己的控制器替代 CAPI + Rancher provisioning 控制器 |
| 状态表达 | 全部用「写意图 + generation / 条件」，任务落库 | 见 §0.3 |

### 6.2 接口面（模块 `provisioning`，集群作用域，另注明者除外）

| 组 | 接口 | 权限 | 关键字段 / 逻辑 | 标准 | 边界 / 依据 |
| --- | --- | --- | --- | --- | --- |
| Cloud Credential（全局） | `POST/GET/PUT/DELETE /api/provisioning/cloud-credentials` | GlobalRole `clusters-create` + 读取限本人与 admin（Rancher：仅创建者与管理员可见） | `{name, description, providerType, data(base64 的 provider 凭据映射)}`；AES-GCM 加密；响应脱敏；被 machine pool 引用时删除 → 409 | 单测加解密与脱敏 | L01；`management/cloudcredential` |
| 节点驱动（全局） | `GET/POST /api/provisioning/node-drivers`；`POST /:id/activate\|deactivate\|refresh` | GlobalRole `nodedrivers-manage`（新增） | 内置列表 ∪ 动态（`url, checksum, uiUrl`）；`refresh` 下载驱动元数据（JSON schema）与二进制并缓存；`whitelistDomains` 是驱动 UI 经平台代理可访问的域名（Rancher 用白名单代理实现），不是对驱动 URL 的限制；Kcloude 保留字段，不做 UI 代理 | 启停真实生效（停用的驱动在创建表单不出现） | L03；`controllers/nodedriver`、webhook `nodedriver` |
| KDM 元数据（全局） | `GET /api/provisioning/kdm/versions?distro=k3s\|rke2`、`GET /kdm/driver-schema?name=`、`POST /kdm/refresh` | 登录用户可读；refresh 需 `settings-manage` | 版本列表带是否推荐/弃用；驱动 schema 供表单渲染；缓存 + 离线兜底 | 地址不可达时返回缓存并标记 `stale: true` | L02 |
| 机器配置（全局，按 provider 分资源） | `POST/GET/PUT/DELETE /api/provisioning/machine-configs/:provider`（`amazonec2`、`azure`、`digitalocean`、`gce`、`linode`、`openstack`、`packet`、`vmwarevsphere`、`oci`、`nutanix`…） | `clusters-create`；仅创建者与 admin 可见 | 字段 schema 来自驱动；被 machine pool 引用时删除 → 409 | 单测：各 provider 字段渲染 | L04；`rke-machine-config.cattle.io` |
| 集群（供给） | `POST /api/provisioning/clusters` | GlobalRole `clusters-create`；创建者自动成为 `cluster-owner` | `{name, description, labels, annotations, kubernetesVersion, cloudCredentialName?, fleetWorkspaceName, defaultPodSecurityAdmissionConfigurationTemplateName?, enableNetworkPolicy, agentEnvVars, agentDeploymentCustomization, paused, rkeConfig{machinePools[], machineGlobalConfig, machineSelectorConfig[], chartValues, upgradeStrategy, registries, additionalManifest, etcdSnapshotRename, localClusterEndpointHeaderOverrides}}`。无 machinePools 即 Custom 集群。校验（422，对齐 webhook `provisioning.cattle.io/v1/cluster/validator.go`）：调用者对 Cloud Credential 有访问权、集群名合法、dataDirectories 合法、machine pool 名唯一、PSA 模板存在、PDB / PriorityClass / systemAgentDataDirectory 合法；版本在 KDM 列表内；etcd 数量约束（推荐 1 或 3、不超过 3）不在 webhook 里，由表单约束与 etcd 成员安全管理落实 | 创建成功 → 集群进入 `Provisioning`，条件随进度更新 | `provisioning.cattle.io/v1`；webhook `provisioning cluster` |
| | `GET /api/provisioning/clusters/:id`、`GET ?cluster=` | 集群可见即可 | spec + status（条件、节点数、版本） | 与集群页一致 | — |
| | `PUT /:id` | cluster-owner | 改 `kubernetesVersion` 触发升级（控制面先、worker 后，并发与 drain 按 `upgradeStrategy`）；改 machine pool 数量触发伸缩；改 machine config 触发滚动替换 | — | L09、L10 |
| | `POST /:id/pause`、`resume` | cluster-owner | `spec.paused=true/false`；暂停期间不协调 | 暂停后改配置不生效 | `provisioning.cattle.io/paused` |
| | `POST /:id/sync` | cluster-owner | 注解 `provisioning.cattle.io/sync=true`，立即协调一次 | — | Rancher 的 force sync |
| | `GET /:id/logs` | cluster-owner | 供给日志流（SSE） | — | `provisioningv2/provisioninglog` |
| | `GET /:id/exportYaml`、`POST /:id/importYaml` | cluster-owner / `clusters-create` | 导出集群 YAML（含机器配置）；导入 YAML 创建集群 | — | D22 |
| | `DELETE /:id` | cluster-owner | drain（按 pool 的 `drainBeforeDelete`）→ 删除机器 → 清理云资源；失败重试与状态；复用 P2 的集群删除钩子 | — | L16；`provisioningv2/cluster/remove` |
| Custom 注册（L05） | `GET /api/provisioning/clusters/:id/registration` | cluster-owner | 返回 `nodeCommand`（server / worker 两类命令）、`windowsNodeCommand`、`insecureCommand`（跳过证书校验）、`manifest`；注册 Token 哈希存储、可重置 | 命令内容单测校验；本地容器模拟节点跑通 | `dashboard/clusterregistrationtoken`、`capr/bootstrap` |
| 机器 | `GET /api/provisioning/machines?cluster=`；`POST /machines/:id/cordon\|uncordon\|drain\|forceDelete`；`GET /machines/:id/sshkeys` | cluster-owner | 机器列表（角色、状态、内部/外部 IP、版本、条件）；节点动作复用 cluster 的节点逻辑；密钥下载审计 | — | L19；`api/steve/machine` |
| ETCD 快照（L11） | `GET/POST /api/provisioning/clusters/:id/etcd-snapshots`、`DELETE /etcd-snapshots/:name`、`POST /:id/restore` | cluster-owner | 配置在 `rkeConfig.etcd{snapshotRetention, snapshotScheduleCron, s3}`；按需创建 = `etcdSnapshotCreate.generation++`；恢复 = `etcdSnapshotRestore{generation, snapshotName, restoreRKE2NodeConfig}`；列表从存储位置回填 | 单测：generation 递增与条件；OrbStack 若无法运行 k3s 则【未验收】 | `rke.cattle.io/v1`、`snapshotbackpopulate` |
| 轮换（L12、L13、I09） | `POST /api/provisioning/clusters/:id/rotateCertificates {services[]}`、`/rotateEncryptionKeys` | cluster-owner | `rotateCertificates{generation, services}` / `rotateEncryptionKeys{generation}`；条件 `CertsGenerated` / `EncryptSecrets` 反映进度 | 单测；真实集群【未验收】 | `planner/certificaterotation`、`encryptionkeyrotation` |
| 集群模板（L14，全局） | `POST/GET/PUT/DELETE /api/provisioning/cluster-templates`、`/cluster-template-revisions`、`POST /revisions/:id/listquestions`、`POST /api/provisioning/clusters/fromTemplate` | GlobalRole `clustertemplates-create`、`clustertemplaterevisions-create`（新增） | 模板：`spec{clusterSpec, questions[]{variable, label, description, type, default, required, options}}`、`members[]{permission, resourceType, resourceName, roleTemplateName}`；从模板创建 = 复制 spec + 填写 answers + 创建成员 CRTB；强制使用模板由设置 `cluster-template-enforcement` 控制（开启后非 admin 必须用模板） | 单测问答渲染与校验 | `cluster_template_types.go`、`management/clustertemplate` |
| 集群密钥 / 私有仓库（L17） | 包含在集群 spec 的 `registries`、`machineGlobalConfig` | cluster-owner | 仓库认证与 TLS 配置下发到节点 Plan 与系统组件 | 单测 | `provisioningv2/secret` |
| unmanaged 节点（L18） | `POST /api/provisioning/machines {cluster, nodeName}` | cluster-owner | 把已存在节点登记为非托管机器 | — | `capr/unmanaged` |
| Agent 环境变量与调度定制（L20，合并 D19） | 集群 spec `agentEnvVars`、`agentDeploymentCustomization`；默认值取设置 `cluster-agent-default-*` | cluster-owner | 渲染 Agent Deployment（tolerations / affinity / resources / PDB / PriorityClass） | 单测 manifest | `AgentDeploymentCustomization` |

### 6.3 节点 Plan 的业务规则（L07）

1. 引导 Token 换发节点凭据；节点凭据只用于该集群。
2. Plan 内容：安装脚本（k3s/rke2 版本来自 KDM）、配置文件（`machineGlobalConfig` 渲染为 `config.yaml`）、证书、加入信息（server 节点地址、Token）、附加清单（`additionalManifest`）、系统组件版本。
3. etcd / control-plane / worker 角色决定加入方式；第一个 server 节点完成前，worker 等待（条件 `Waiting`）。
4. etcd 节点移除必须是成员安全移除（L10）。
5. 节点升级通过 Plan 滚动，受 `upgradeStrategy` 控制。
6. 供给集群首次就绪后，节点 Plan 的附加清单里包含现有 P2 的 Agent manifest（`/v1/import/<clusterId>/<token>.yaml`），集群自动以 Agent 模式接入平台，复用现有隧道与同步。
7. `importMode=provisioned` 的集群删除沿用 Agent 模式的容错语义：下游清理失败不阻断平台数据清理，记录警告。

### 6.4 P8 验收边界

- 单测：驱动参数渲染、凭据加解密、集群配置 → k3s/rke2 配置与 Plan 渲染、状态机、升级策略、模板问答、删除流程。
- 本地：校验 Custom 注册命令 / manifest 内容；尝试在 OrbStack 内以 privileged 容器运行 k3s 模拟节点，跑通「创建 → Active → 加节点 → 升级 → 快照 → 删除」；环境不支持则记录为【未验收】。
- 云驱动、S3、KMS：标注「已实现、未真实验收」，界面在驱动与选项旁标注。

---

## 7. P9 托管集群与集群驱动

对应矩阵 M01–M08。服务归属【已定 Q7】：与 P8 共用 `kcloude-provisioning`，自研控制器直接调云 SDK，不安装 operator chart（Kcloude 没有「本地集群」，operator chart 没有落脚点）。无真实云环境：代码 + 模拟云 API 的单测，界面标【未验收】。

| 接口 | 权限 | 请求 → 响应 | 逻辑 | 标准 | 边界 / 依据 |
| --- | --- | --- | --- | --- | --- |
| `GET/POST /api/provisioning/kontainer-drivers`；`POST /:id/activate\|deactivate\|refresh\|delete` | GlobalRole `kontainerdrivers-manage`（新增） | 动态驱动：`{name, url, checksum}`；内置 `aks`、`eks`、`gke`（`builtin=true`） | 内置可停用不可删除；动态可删；`refresh` 重新下载驱动元数据；停用的驱动不出现在创建表单 | 启停真实生效；审计 | `kontainer_types.go`、`management/drivers`、norman `kontainerdriver.*` |
| `POST /api/provisioning/clusters`（托管） | GlobalRole `clusters-create`；创建者成为 `cluster-owner` | `{name, description, labels, fleetWorkspaceName, cloudCredentialName, aksConfig \| eksConfig \| gkeConfig}` | ①校验凭据存在且 provider 匹配（422）；②创建平台集群记录（`importMode=hosted`）；③控制器调云 API 创建集群；④条件随进度更新 | 云端集群真实出现（模拟环境断言 SDK 调用参数） | `management/{aks,eks,gke}`、`dashboard/hostedcluster` |
| `POST /api/provisioning/clusters`（导入已有托管集群） | `clusters-create` | `{name, cloudCredentialName, aksConfig{resourceGroup, name, resourceLocation} \| eksConfig{name, region} \| gkeConfig{projectName, name, zone/region}, import: true}` | 通过云 API 取集群端点与凭据（AKS 凭据列表、EKS 描述 + Token、GKE 描述 + Token）→ 生成 kubeconfig 存入集群记录 → 以 kubeconfig 模式接入 | 导入后集群 `Ready`，可用全部集群功能 | — |
| `GET /api/provisioning/clusters/:id` | 集群可见 | spec + status（条件 `Created`、`Updated`、`Ready`、`Waiting`、`BackendUpdateSynced`、`FrontendUpdateSynced`、版本、节点组、端点） | 周期刷新（设置 `aks-refresh` / `eks-refresh` / `gke-refresh`，默认 300 秒）从云 API 同步状态与版本 | 状态与云一致 | `clusterupstreamrefresher` |
| `POST /api/provisioning/clusters/:id/refresh` | cluster-owner | — | 立即同步上游；同步中 → 409 | — | — |
| `PUT /api/provisioning/clusters/:id` | cluster-owner | 节点组伸缩（`nodePools[].count/min/max`）、版本升级、标签 | 命令式变更：平台 spec 为期望状态，控制器下发到云端并回写进度；升级失败回滚到云端当前版本并写条件 | — | `dashboard/kubernetesprovider`、`imperative-api-extension` |
| `DELETE /api/provisioning/clusters/:id` | cluster-owner | `{deleteFromCloud: bool}` | 默认同时删除云端集群；`deleteFromCloud=false` 仅移出平台 | — | — |

**托管集群配置字段（对齐 Rancher，创建表单用）**

- AKS：`resourceLocation`、`resourceGroup`、`dnsPrefix`、`kubernetesVersion`、`network{virtualNetwork, subnet, serviceCidr, dnsServiceIp, plugin, loadBalancerSku, ...}`、`nodePools[]{name, count, mode, vmSize, osDiskSizeGB, availabilityZones, maxPods, enableAutoScaling, minCount, maxCount, nodeLabels, nodeTaints, tags, osType, osDiskType}`、`privateCluster`、`managedAAD`、`tags`、`monitoring`。
- EKS：`region`、`nodeGroups[]{name, instanceType, desiredSize, maxSize, minSize, subnets, launchTemplate, gpu, spot, managed, diskSize, sshKey, tags, labels, taints, version, userData, nodeRoleArn}`、`privateAccess`、`publicAccess`、`publicAccessSources`、`securityGroups`、`subnets`、`loggingTypes`、`serviceRole`、`secretsEncryption`、`kmsKey`、`ebsCsIDriver`。
- GKE：`projectName`、`region`/`zone`、`clusterIpv4Cidr`、`masterVersion`、`nodeVersion`、`machineType`、`network`、`subnetwork`、`privateClusterConfig`、`masterAuthorizedNetworks`、`networkPolicyEnabled`、`ipAllocationPolicy`、`autoscaling`、`releaseChannel`、`locations`、`monitoringConfig`、`authenticatorGroupsConfig`、`databaseEncryption`、`workloadIdentityConfig`、`nodePools[]{name, initialNodeCount, autoscaling, config{machineType, diskSizeGb, labels, taints, imageType, serviceAccount, oauthScopes, preemptible, accelerators, workloadMetadataConfig, shieldedInstanceConfig}}`。

完整字段清单在实现时以 v2.11.0 的 `aks.cattle.io/v1`、`eks.cattle.io/v1`、`gke.cattle.io/v1` 类型与 rancher-dashboard 表单为准逐项核对（Q 列入矩阵）。
**operator 权限与凭据下发（M06）、operator 生命周期（M08）**：Kcloude 自研控制器等价实现——云凭据按集群引用解密后只在控制器内存使用；控制器作为 provisioning 服务的后台任务运行，失败重试有上限并写条件。

**凭据续期**：EKS / GKE 的 kubeconfig 凭据是云 CLI 生成的短生命周期 Token，控制器按 `eks-refresh` / `gke-refresh`（默认 300 秒）重新生成并更新集群记录；AKS 使用长期凭据。不续期会在十几分钟后失联，单测用模拟云 SDK 断言续期调用。

**验收边界**：全部【未验收】；单测用模拟云 SDK 覆盖创建、导入、刷新、伸缩、升级、删除六条路径与错误路径；界面在托管集群入口标注「未真实验收」。

**实施状态（2026-12-29）**：已按 Q7 完成自研控制器、可配置云 REST 适配器（AKS/EKS/GKE）、`provisioning_kontainer_drivers` 表、`*-refresh` 设置、托管集群 CRUD/导入/刷新/删除/伸缩/升级回滚、kubeconfig 加密回写、EKS/GKE Token 续期、RBAC 与前端三 Tab 页面；单测、本地模拟云 API 运行时验收、`build-all`/`test-all`/`npm run build` 均通过。真实云 API/凭据、真实云端 kubeconfig 与资源同步、前端浏览器验收等未完成/未验收项见 `docs/PENDING_ACCEPTANCE.md` 与 `docs/P9_IMPLEMENTATION_NOTES.md`。

---

## 8. P10 集群工具与默认仓库

对应矩阵 O01–O06、F06。版本以 rancher-charts release-v2.11 的 `106.0.0` 资产为准（文档里 NeuVector 版本有出入，实现时核对）。

### 8.1 统一安装器（已按 Q8 定稿）

放在 `kcloude-workload`（已有 Helm 队列、impersonation、Catalog 解析、操作记录），作为 `cluster-tools` 资源；P5 的 Monitoring / Logging / alerting-drivers 安装入口迁移到它，`kcloude-observability` 的 `stacks/*` 路由改为委托或下线；fleet 的 Helm 封装同样收敛。

| 接口 | 权限 | 请求 → 响应 | 逻辑 | 标准 | 边界 |
| --- | --- | --- | --- | --- | --- |
| `GET /api/workload/cluster-tools?cluster=` | 集群可见 | — → 工具目录：`{id, name, version, installed, enabled(Feature), status, namespace, chartName, repoName, description, acceptance}` | 目录来自默认仓库 `rancher-charts`（P4b seed）；`installed/status` 实时计算（主 release + 工作负载就绪） | 与 `helm list` 一致；未安装时 `status=not-installed` | 工具：monitoring、logging、alerting-drivers、istio、gatekeeper、neuvector、longhorn |
| `GET /api/workload/cluster-tools/:id/values-schema` | 集群可见 | `?version=` → 表单 schema | 由 chart `values.yaml` / `questions.yaml` 生成；每个工具维护一份精简表单定义（对照 chart values 与 dashboard 表单选项，Kcloude 风格） | — | 不复制 Rancher UI |
| `POST /api/workload/cluster-tools/install` / `upgrade` | RoleTemplate `cluster-owner`（Rancher：集群工具由集群 owner 安装） | `{cluster, tool, version, values, projectId?}` → 操作记录 | 复用 Helm 操作：多 chart 顺序安装（CRD chart 在前）、impersonation、审计 | 安装后工具状态 `ready` | 同一工具安装中 → 409 |
| `POST /api/workload/cluster-tools/:id/configure` | cluster-owner | `{values}` | 以 helm upgrade 写回 values（沿用 P5 的 `configure` 语义） | values 真实生效 | — |
| `POST /api/workload/cluster-tools/uninstall` | cluster-owner | `{cluster, tool}` | 只卸主 release，保留命名空间与 CRD（P5 已定的卸载语义） | 用户资源不丢 | — |
| `POST /api/workload/cluster-tools/remove-crds` | cluster-owner | `{cluster, tool}` | 只删该 chart 清单内的 CRD（沿用 P5 实现） | — | 前端二次确认 |
| `POST /api/workload/cluster-tools/:id/launch` + `/v1/tool-proxy/:cluster/:tool/*` | 集群 owner（NeuVector / Longhorn 的 UI 入口） | 票据换会话 → 代理到集群内 Service | 沿用 Grafana 的「票据 + 签名 cookie」模式，代理以调用者身份经 K8s Service 代理鉴权 | 未安装 → 412 | 对应 Rancher 的 Launch 按钮 |

### 8.2 专属资源页面

| 工具 | 资源（live CR，未安装 → 412） | 开关 | 验收 |
| --- | --- | --- | --- |
| Istio | `networking.istio.io` VirtualService、DestinationRule（kcloude-network 新增 `istio-virtual-services`、`istio-destination-rules`） | Feature `istio-virtual-service-ui`（默认开） | OrbStack 安装 Istio → 创建 VS/DR 真实生效 |
| OPA Gatekeeper | `constraints.gatekeeper.sh` Constraint、`templates.gatekeeper.sh` ConstraintTemplate（kcloude-config 新增） | — | 安装后创建模板与约束，违规 Pod 被拒绝 |
| NeuVector | 状态页 + Launch | — | 安装/卸载/状态 |
| Longhorn | 状态页 + Launch | — | 安装/卸载/状态（OrbStack 多节点限制如实记录） |
| Monitoring / Logging | 沿用 P5 | — | — |

内置角色：`project-monitoring-readonly`、`events-view` 补齐（`monitoring-ui-view` 已在 P5 完成）；工具页面权限以下游 K8s RBAC（chart 自带的 ClusterRole）为最终边界。

**验收**：OrbStack 逐个真实安装 / 升级 / 卸载 / 读状态；装不上的如实记录为【未验收】；卸载不丢用户资源。

**实施状态（2026-12-30）**：已在 `kcloude-workload` 实现 `/api/workload/cluster-tools*` 与 `/v1/tool-proxy`，统一管理 7 个集群工具；`/api/observability/stacks*` 委托兼容并切换前端 API；新增 Istio VirtualService/DestinationRule 与 Gatekeeper ConstraintTemplate/Constraint 页面/API，Feature `istio-virtual-service-ui` 默认开启并新增迁移 `20261231_p10.sql`。OrbStack 真实验收覆盖 Monitoring 状态、Logging 全生命周期、alerting-drivers、Istio、Gatekeeper（真实违规 Pod 拒绝/放行）与 NeuVector Manager UI 代理；Docker Desktop 迁移后复验 Monitoring、Logging、Istio、Gatekeeper；NeuVector/Longhorn 完整就绪受限、alerting-drivers arm64 镜像限制、浏览器验收与 P8 前端未完成项见 `docs/PENDING_ACCEPTANCE.md` 与 `docs/P10_IMPLEMENTATION_NOTES.md`。

---

## 9. P7 系统设置、审计、通知、收尾（最后执行）

对应矩阵 A01–A14、B01–B15、D04、D15、D17、D19–D23、E01–E14、F01–F20、J01–J12、H14、P01、P04。

### 9.1 用户、Token 与认证（kcloude-auth、kcloude-system）

| 接口 | 权限 | 请求 → 响应 | 逻辑 | 标准 | 边界 / 依据 |
| --- | --- | --- | --- | --- | --- |
| `POST /api/system/tokens` | 登录用户 | `{description, clusterId?, ttlMinutes?}` → `{id, token(仅此一次), description, clusterId, ttl, expiresAt, enabled, expired, isDerived, current}` | **scope 改为继承创建者的全部权限与组**，不再接受角色名列表；`clusterId` 给出时该 Token 只对这个集群有效；TTL 上限取设置 `auth-token-max-ttl-minutes`（默认 129600）；Token 只存哈希 | Token 的授权结果与创建者逐请求一致；越集群访问 403 | `authn_types.go` Token；`pkg/auth/tokens` |
| `PUT /api/system/tokens/:id`、`DELETE /:id` | 本人或 admin | `{description, enabled}` / — | 启停、改描述；删除 = 吊销 | 吊销后立即 401 | — |
| `GET /api/system/tokens?all=` | 本人；admin 可 `all=true` | — | 默认排除 `isDerived`（会话派生）Token；每次使用更新 `lastUsedAt`（节流）与 `activityLastSeenAt` | — | — |
| 清理循环（无接口） | — | — | 周期删除已过期 / 已吊销且超过保留期的 Token；单测 | 无过期 Token 残留 | `purge_daemon.go` |
| `POST /api/security/profile/refreshAuthProviderAccess` | 本人 | — | 触发本人所属 Provider 的组与属性刷新 | 组变更后权限刷新 | `user_attribute_handler.go` |
| `GET/PUT /api/security/profile/preferences` | 本人 | `{key: value}` | 用户偏好键值表 `security_user_preferences`（表格列宽/排序、每页数量、语言等） | 保存后生效 | `api/steve/userpreferences` |
| 用户属性（无独立接口，随用户返回） | — | `extra`、`groupPrincipals`、`lastRefresh` | 新表 `security_user_attributes`；Provider 登录与周期刷新时更新 | — | A02 |
| 用户字段 | — | `lastLogin`、`mustChangePassword` | 登录写 `lastLogin`（缺省取设置 `user-last-login-default`）；`first-login=true` 时首个登录用户成为管理员并置 false；`mustChangePassword` 用户登录后必须改密 | — | A11、A14 |
| 不活跃用户 | — | — | 设置 `disable-inactive-user-after`、`delete-inactive-user-after`、`user-retention-cron`、`user-retention-dry-run`；定时任务按设置禁用 / 删除 | 默认关闭；开启后 dry-run 只报告 | A13 |
| 用户删除级联 | admin | — | 清理 Token、全部绑定、偏好、属性、Provider token | 单测 | `user_cleanup.go` |
| 密码最小长度 | — | — | 用户密码（含重置）不得少于设置 `password-min-length`（默认 12）；Kcloude 自有密码策略继续生效 | — | 与自有 `passwordPolicy` 并存 |
| `no-default-admin` | — | — | 设置非空时启动不创建内置 admin | — | B13 |
| 旧 API Token 处理【已定 Q12】 | — | — | 上线时把 `system_token_secrets` 中按角色列表授权的旧 Token 置为失效（不迁移）；文档给出手工清理语句；新 Token 一律「继承用户权限 + 可选集群范围」 | 旧 Token 请求立即 401；新 Token 行为符合 §9.1 第一行 | 决策：不迁移、直接废弃 |

会话与 kubeconfig 设置：`auth-user-session-ttl-minutes`（960）、`auth-user-session-idle-ttl-minutes`（960，且 ≤ 前者）、`kubeconfig-default-token-ttl-minutes`（43200）、`kubeconfig-generate-token`（Kcloude 始终内嵌 Token，false 时返回明确错误）。Kcloude 自有 `sessionTimeout` 保留，Rancher 键作为其细分。

### 9.2 RBAC 补齐（kcloude-auth）

| 项 | 内容 | 标准 |
| --- | --- | --- |
| RoleTemplate 字段（B01） | 增加 `hidden`、`labels`（聚合标签）、`projectCreatorDefault`、`clusterCreatorDefault`（创建 Project / Cluster 时自动为创建者建绑定）；`administrative` 在 v2.11.0 已废弃（类型注释「no longer used」），只保留字段不做逻辑；校验按 webhook `roletemplate`：必须有 context 与 rules、builtin 不可改、locked 不可删、context 变更限制 | 单测 |
| 内置角色全集（B02） | 补 9 个 GlobalRole：`restricted-admin`、`user-base`、`clusters-create`（P8）、`nodedrivers-manage`（P8）、`kontainerdrivers-manage`（P9）、`features-manage`、`clustertemplates-create`（P8）、`clustertemplaterevisions-create`（P8）；`view-rancher-metrics` 在 Kcloude 没有对应物（Rancher 自身指标的只读角色），不纳入；补 RoleTemplate：`create-ns`、`workloads-view`、`ingress-manage/view`、`services-manage/view`、`secrets-manage/view`、`configmaps-manage/view`、`persistentvolumeclaims-manage/view`、`serviceaccounts-manage/view`、`projectroletemplatebindings-manage/view`、`project-monitoring-readonly`、`monitoring-ui-view`（P5）、`events-view`、`backups-manage`（Kcloude 落为 GlobalRole，见 5.1） | 规则内容逐项对照 `role_data.go`；单测 |
| 新用户默认角色（B03） | 创建用户时为每个 `newUserDefault=true` 的 GlobalRole 建绑定（默认 `user`） | 新用户登录后权限正确 |
| `restricted-admin` | 下游集群等同 admin；不能管理全局管理员与受限管理员、不能创建或修改超出自身权限的全局角色；Rancher 另有「不能访问本地集群」，Kcloude 没有本地集群，不适用。v2.11.0 源码里只找到常量定义（`pkg/rbac/common.go:35-41`），具体限制清单实现时对照 dashboard 行为核对 | 权限矩阵 |
| PRTB ServiceAccount 主体（B05） | `serviceAccount` 作为主体，下游 RoleBinding 的 subject 为 ServiceAccount | OrbStack |
| 管理员也走 impersonation（B06）【已定 Q10】 | `ClientsForClusterFromContext` 对全局管理员同样以本人身份 impersonation；平台在每个接入集群自动维护 `kcloude-platform-admin` ClusterRoleBinding（cluster-admin），绑定全部全局管理员（接入时与角色授予时 reconcile）；后台任务继续用系统身份，但限定资源范围并审计 | 审计里能看到真实用户；管理员不会因为平台凭据绕过下游审计 |
| 聚合角色模板（B07） | Feature `aggregatedroletemplates`（默认关）；开启后自定义 RoleTemplate 的下游 ClusterRole 使用 `aggregationRule` | 单测；实验特性 |
| 全局命名空间访问（B10） | 核对结论：`norman/customization/globalnamespaceaccess` 是旧版 `members` 字段的处理（`cluster/validator.go:120`），不是独立权限机制。需要等价的是两点：GlobalRole 的 `inheritedClusterRoles` 让持有者在全部集群自动获得指定集群角色；全局规则里的命名空间级资源在所有命名空间生效，授权结果返回 `AllNamespaces` | 单测 |
| 系统账号（B11） | 系统身份允许的动作白名单；越界拒绝并审计 | 单测 |
| RBAC 资源保护（B12） | 通用写接口拒绝修改平台托管的下游 Role / RoleBinding / ClusterRole / ClusterRoleBinding（标签 `kcloude.io/managed=true`）→ 403 带原因 | OrbStack |
| webhook 规则全集（B15、P01） | 建立「27 条规则 → Kcloude 实现位置」对照表，逐条补齐缺失校验（在对应服务的创建/更新校验里实现，不用 webhook） | 对照表 + 单测 |
| 遗留全局角色【已定 Q9】 | 下线 `developer`、`viewer`、`standard-user`：删除内置规则、RBAC 别名、种子 `security_roles` 中的对应行，以及网关 `developerWritePrefixes` 等依赖旧角色名的分支；现有绑定不迁移、直接废弃 | 下线后旧角色用户的请求被 403 并带原因；`user` 角色用户不受影响；单测 |

### 9.3 集群管理补齐（kcloude-cluster）

| 接口 | 逻辑 | 标准 | 矩阵 |
| --- | --- | --- | --- |
| `GET /api/cluster/clusters`、`/:id` 增加 `resourceStats`（CPU / 内存 / Pod 的容量、请求量、限制量）与 `componentStatus`（agent、fleet、system-upgrade-controller、已装集群工具） | 从节点与 Pod 实时统计；组件状态按真实 Deployment / CRD 判断 | 与 `kubectl describe nodes` 的 Allocated resources 一致 | D04、D15、D17 |
| `PUT /clusters/:id` 支持 `agentDeploymentCustomization`；默认值取设置 `cluster-agent-default-affinity` / `-priority-class` / `-pod-disruption-budget`；Feature `cluster-agent-scheduling-customization`（默认关）控制自动创建 PDB / PriorityClass | 渲染到 Agent Deployment | 单测 manifest | D19 |
| 设置 `agent-tls-mode`（strict / system-store）、`cacerts` | 渲染 Agent manifest：strict 要求有效证书与 CA；system-store 使用系统根证书 | 单测；OrbStack 各验一次 | D20 |
| Feature `managed-system-upgrade-controller`（默认开）：`upgradeKubernetes` 时若未安装 SUC，自动安装 chart 后再下发 Plan | 替代现在「未安装即拒绝」 | OrbStack 边界如实记录 | D21 |
| `GET /clusters/:id/exportYaml`、`POST /clusters/importYaml` | 导出集群定义（供给集群含机器配置）；导入 YAML 创建集群 | 单测 | D22 |
| D23 集群认证 Token 与用户属性下发 | 保持 Kcloude 网关逐请求校验路径，补等价性测试 | 单测 | D23 |
| P04 多活隧道 | 不在本阶段，记录为 HA 设计项 | — | P04 |

### 9.4 资源面补齐

| 项 | 内容 | 标准 | 矩阵 |
| --- | --- | --- | --- |
| 工作负载 | 表单支持多容器（sidecar）；删除只写数据库的潜伏分支；`terminal` 动作改名 `exec`（一次性只读命令）并补容器选择；工作负载页「YAML 导入」补 dry-run / diff；diff 改为服务端 dry-run 语义（server-side apply dry-run 后比较）；健康条件（可用/进度/副本）与公共端点（NodePort / LoadBalancer / hostPort / Ingress 主机）；Windows 工作负载：节点选择器、污点与平台专属字段的校验 | 与 `kubectl` 一致；单测 | E01、E02、E09、E12、E13、E14 |
| Agent informer | 新增 `namespaces`、`serviceaccounts`、`endpoints`；resync 周期非 0（默认 5 分钟）；断线重连后全量对齐验收 | 重连后数据一致 | E10 |
| Service | 支持 `ExternalName`；selector 支持 `matchExpressions`；Service 自身 labels 不再被写成 selector | 单测 + OrbStack | F01 |
| 端点视图 | `GET /api/network/services/:id/endpoints`（Endpoints / EndpointSlice 汇总 + 公共端点） | 与 `kubectl get endpoints` 一致 | F04 |
| Ingress 主机名生成 | 空 host 且已配置 `server-url` 或 `ingress-ip-domain` 时自动生成 `<name>.<ns>.<suffix>` | 单测 | F16 |
| PVC / StorageClass | PVC 创建支持 `volumeMode`、`dataSource`（快照 / PVC 克隆）、`selector`；StorageClass 支持 `mountOptions`、`allowedTopologies`；默认类切换原子化 | OrbStack | F07、F09 |
| Secret 明文权限 | `values` 动作按资源权限 `secrets get` 判定（Rancher：能 get secrets 即可看），不再绑定「config 模块写权限」 | 权限矩阵 | F12 |
| CRD 管理 | `k8s/crds` 增删改查；删除含 CR 的 CRD 必须显式选 cascade 策略 | OrbStack | F18 |
| APIService 状态 | `GET /api/k8s/apiservices`（Available / 不原因） | — | F19 |
| OCI 仓库目录 | 现有 Catalog 已支持 OCI 仓库与 Registry 根枚举，矩阵改为 implemented | 核对 | F20 |
| 命名空间删除保护（C09） | 核对结论：v2.11.0 的 `deleteNamespace` webhook 拦的是「经 K8s API 直接删除」这一操作（rancher-webhook `core/v1/namespace/deleteNamespace.go`），用来保护 Rancher 项目的后端命名空间；Kcloude 没有这种后端对象，等价物是现有的系统命名空间保护（D24）。不新增工作，矩阵改标 | 核对记录 | C09 |
| 命名空间容器默认资源限制校验（C10） | 创建 / 更新带 `field.cattle.io/containerDefaultResourceLimit` 注解的命名空间时，校验 request ≤ limit、数值合法（对齐 webhook `requestlimits.go`） | 单测 | C10 |
| Project 删除与成员命名空间（C12） | 核对结论：Rancher 删除 Project 只删它的后端资源（`project_handler.go:143`），**不删除成员命名空间**，只解除归属。矩阵里的「级联 Namespace 选项」撤回；P7 只需核对 Kcloude 删除 Project 时成员命名空间保留、归属被清理 | OrbStack | C12 |

### 9.5 设置与 Feature Flag（kcloude-system）

| 项 | 内容 | 标准 |
| --- | --- | --- |
| 设置注册表 | 每个设置键登记：名称、默认值、是否只读、校验函数、消费方；`PUT /api/system/settings/:key` 走校验；Rancher 156 键逐项定级（实现 / 自有保留 / 不纳入），产出「键 → 消费方 → 测试」清单 | 每个保留键有消费方与单测；无消费方的 6 个旧键（`oidc`、`oidcIssuer`、`ldap`、`saml`、`admission`、`apiTokens`）移除 |
| 默认值一致 | `auditRetention`、`mfa`、`license` 前后端默认值统一 | 单测 |
| 新增 Rancher 键（有消费方） | 会话与 Token（见 9.1）、`first-login`、`password-min-length`、`no-default-admin`、`user-*`、`auth-user-info-*`、`server-url`、`system-default-registry`、`agent-*`、`cacerts`、`rke-metadata-config`、`kdm-branch`、`rke2-default-version`、`k3s-default-version`、`chart-default-*`、`partner-chart-default-*`、`rke2-chart-default-*`、`*-refresh`、`cluster-template-enforcement`、`fleet-default-workspace-name`、`helm-max-history`、`ingress-ip-domain`、`install-uuid`、`system-managed-charts-operation-timeout`、`system-feature-chart-refresh-seconds`、`machine-provision-image*`、`system-agent-*`、`wins-agent-*`、`csi-proxy-agent-*`、`s3-bucket-check-timeout`、`imported-cluster-version-management`、`rotate-certs-if-expiring-in-days`、`authorization-cache-ttl-seconds`、`authorization-deny-cache-ttl-seconds`、`audit-log-*`（Kcloude 以设置实现 Rancher 的启动参数语义）。`system-default-registry` 的消费方是 Agent 镜像、节点 Plan 的系统镜像、集群工具 chart 的镜像前缀 | 各键被真实消费 |
| 品牌与横幅 | `ui-brand`、`ui-pl`、`ui-banners`、`ui-banner-header/footer/login-consent`、`ui-custom-links`、`ui-logo-light/dark`、`ui-theme`、`ui-offline-preferred`：前端读取后以 Kcloude 自己的样式渲染品牌名、Logo、横幅、链接；Rancher 自身 UI 专用键（`ui-dashboard-*`、`ui-index`、`ui-path`、`ui-extension*`、`api-ui-version` 等）不纳入 | 前端构建通过；截图留档 |
| Feature Flag 模型 | 表 `system_features`：`{name, value, locked, default, dynamic}`；`GET/PUT /api/system/features/:name`（GlobalRole `features-manage`）；非 dynamic 的改动响应带 `restartRequired: true`；依赖校验（`continuous-delivery` 需 `fleet`，`rke2` 需 `provisioningv2`，`provisioningv2-fleet-workspace-back-population` 需 `provisioningv2`）；`token-hashing` 在 Kcloude 恒为开（Token 一直是哈希存储）且不可关 | 26 个逐个定级：可动态切换——`unsupported-storage-drivers`（P8）、`istio-virtual-service-ui`（P10）、`cluster-agent-scheduling-customization`、`aggregatedroletemplates`、`provisioningv2-fleet-workspace-back-population`、`token-hashing`（恒为开）；启动级——`fleet`、`continuous-delivery`、`managed-system-upgrade-controller`、`rke2`、`provisioningv2`、`provisioningv2-etcd-snapshot-back-population`；恒为开不可关（Kcloude 核心能力）——`multi-cluster-management`、`auth`；不纳入（Rancher 内部机制或无对应物）——`imperative-api-extension`、`clean-stale-secrets`、`legacy`（v2.11.0 没有任何消费方）、`mcm-agent`、`embedded-cluster-api`、`harvester*`、`rke1-*`、`uiextension`、`ui-sql-cache` |

### 9.6 用户通知（H14，kcloude-system）

| 接口 | 权限 | 逻辑 | 标准 |
| --- | --- | --- | --- |
| `GET /api/system/notifications?unread=`、`POST /:id/markRead`、`POST /markAllRead` | admin 与相关集群 owner 可见 | 等价 RancherUserNotification：`{componentName, severity(info\|warning\|critical), type, message, created, unread}`；由控制器产生：证书临期、扫描失败、备份 `Stalled`、升级失败、Agent 断连超阈值 | 每类事件至少一条真实通知 |

### 9.7 审计对齐（J05、J06）

| 项 | 内容 | 标准 |
| --- | --- | --- |
| 级别 | 设置 `audit-log-level`：0 关闭、1 元数据（方法、路径、用户、响应码、头部）、2 + 请求体、3 + 响应头与响应体；登录请求始终记录请求体（脱敏）。默认级别：Rancher 是 0（关闭，`main.go:139`）；Kcloude 默认 1（元数据），因为自有的审计查询与转发依赖至少元数据，可在设置里改为 0 关闭——这是自有功能保留带来的唯一默认值差异 | 各级别单测 |
| 覆盖 | 网关全部 `/api/*`（含 401 / 403 与原因）；`/k8s/clusters/*` kubeconfig 代理（方法、资源、子资源，exec / shell / port-forward 单独标记）；`/v1/cluster-shell`、`/v1/pod-terminal`、`/v1/tool-proxy`；各服务的 `/internal/audit` 与网关同一格式 | 权限矩阵每条拒绝都有审计记录 |
| 字段与脱敏 | JSON 行：`requestURI`、时间戳、`responseCode`、脱敏后的请求/响应头与体、`requestUser`（`--as`）、`requestGroups`（`--as-group`）、来源 IP、`resourceType/resourceId/cluster/namespace/action`；脱敏头 `Cookie`、`Authorization`、`X-Api-*`、`X-Internal-Token`；脱敏字段 `credentials`、`password`、`token`、`secret`、`privateKey`、`certificate`、`spKey`、`spCert`、`oauthCredential`、`serviceAccountCredential`、`applicationSecret` | 审计库中搜不到明文密钥 |
| 留存 | `audit-log-maxage`（10，Rancher `main.go:116` 的默认值）、`audit-log-maxbackup`（10）、`audit-log-maxsize`（100MB）对文件；DB / ES 留存沿用 `auditRetention` 且默认值一致 | 轮换单测 |
| 转发（自有保留） | Kafka / Webhook / Syslog 转发覆盖全部审计来源 | 一种转发真实验证 |

### 9.8 Support Bundle（J08）—— 不纳入（已定 Q4）

Rancher v2.11.0 的 `/v1/generateSUSERancherSupportConfig` 属于 SUSE CSP adapter（`pkg/api/steve/supportconfigs/generator.go`：未装 adapter 返回 501，内容是许可与计量配置），而 `计划.md` §7 已把 CSP adapter 列为不纳入。处置：矩阵 J08 改为 `not-applicable`，P7 不实现 Support Bundle，`计划.md` §8 P7 第 5 条同步删除；如将来需要诊断包，作为 Kcloude 自有功能另立，不占本计划。

### 9.9 清理与总回归

1. 假成功检查：全量扫「只改数据库不执行真实动作」「忽略依赖错误仍返回 200」「前端占位与后端不一致」「无消费方的设置」。
2. 更新部署文档、Compose、环境变量、`gen-seed.mjs`、测试说明；下线清单汇总（表、接口、页面、菜单、RBAC、环境变量）。
3. 全量回归：三项门禁 + §12 权限矩阵 + 各阶段验收项。
4. 输出最终版矩阵与「未实现 / 未验收清单」。

---

## 10. 横切要求：每个阶段新增模块必须完成的登记

来自 `RANCHER_BUSINESS_ALIGNMENT_PLAN.md` 附录 B8 与 P0+ 复核，漏一项都会造成越权或残留：

| # | 登记 | 位置 |
| --- | --- | --- |
| 1 | `knownAPIModules` 登记模块；`resourceScope` 声明作用域（未登记默认拒绝，P5 A1） | `kcloude-auth/internal/rbac/permission.go` |
| 2 | `resourceAlias`、`PermissionForRequest` 特例、`readOnlyPostActions` | 同上 + `kcloude-gateway/cmd/server/authorize.go` |
| 3 | 内置 GlobalRole / RoleTemplate 规则 | `kcloude-auth/internal/rbac/builtin.go` |
| 4 | 网关 `Services` 表、`isClusterScopedPath`、`developerWritePrefixes`、`adminOnlyReadPrefixes`、`proxyRequestTimeout` | `kcloude-gateway/cmd/server/{main,authorize,proxy}.go` |
| 5 | 前端 `CLUSTER_SCOPED_MODULES` / `isClusterScoped`（与网关保持一致）、菜单、路由 | `kcloude-web/src/{api/client.js,menu.jsx,App.jsx}` |
| 6 | 集群删除：加入 `cleanupServiceURLs()` 或实现 `ClusterCleanup` 钩子；`invalidateResourceCache` 表清单 | `kcloude-cluster/cmd/server/{cleanup_p2.go,main.go}` |
| 7 | 表结构只改 `gen-seed.mjs`，不手改 `01_schema.sql`；下线的表在文档列出 | `backend/deploy/scripts/gen-seed.mjs` |
| 8 | `.env.example`、`backend/README.md`、`scripts/README.md` 同步 | — |
| 9 | 矩阵与阶段记录更新（状态、证据、验收方式） | `docs/RANCHER_*.md` |
| 10 | 下线功能的旧数据：不迁移，文档给出手工清理语句 | 对应阶段文档 |

每个阶段结束的门禁：`bash scripts/build-all.sh`、`bash scripts/test-all.sh`、`cd kcloude-web && npm run build`、新增 Go 单测、权限矩阵相关项、假成功检查、矩阵更新。

---

## 11. 执行顺序、暂停点与提交

| 序 | 阶段 | 内容 | 提交 | 暂停 |
| --- | --- | --- | --- | --- |
| 1 | P5 收尾 | §3：环境、文档、真实验收、清理 | 1 次 | 是 |
| 2 | P4b | §4 | 1 次 | 是 |
| 3 | P6 | §5 | 1 次 | 是 |
| 4 | P8 | §6：方向已定（Q6）。进入本阶段先出**编码级设计**（数据表、节点 Plan 格式、状态机、控制器清单）交你确认，再编码；实现分三步——P8a 凭据 / KDM / 驱动 / 机器配置 / 模板，P8b Custom 集群 + 节点 Plan + 生命周期，P8c 升级 / 快照 / 轮换 / 删除 | 每步 1 次（已定 Q11） | 编码级设计确认 + 阶段末 |
| 5 | P9 | §7 | 1 次 | 是 |
| 6 | P10 | §8 | 1 次 | 是 |
| 7 | P7 | §9：按 9.1 → 9.2 → 9.3/9.4 → 9.5/9.6 → 9.7 → 9.9 推进 | 每大步 1 次 | 阶段末 |

每个暂停点的汇报格式沿用 `计划.md` §13：完成项、验收证据、未完成与未验收清单、下一阶段范围。

---

## 12. 决策记录（14 项，均已按推荐定稿）

v1 列出的 14 个确认项，用户指示「按推荐生成计划」，以下推荐全部采纳。各决策的落地位置见括注。

| # | 问题 | 采纳的决策（推荐） |
| --- | --- | --- |
| Q1 | P5 真实验收需要启动本地环境：Docker 里的 MySQL / Redis / ES / Kafka、13 个 kcloude 服务、用 Agent 导入 OrbStack、在 OrbStack 内安装 webhook / 邮件接收器等辅助组件。是否允许？ | 允许；验收后按 §3.1 P5-R4 清理辅助资源 |
| Q2 | 验收后 Monitoring 是否保留在 OrbStack（P6 的 CIS 失败告警与 P10 依赖它）？ | 保留；其余（Logging、alerting-drivers、`p5-obs-test`）清理 |
| Q3 | CIS 的实现方式：安装 `rancher-cis-benchmark` chart 复用 operator（标准 Benchmark 与 Rancher 完全一致），还是自研执行器？ | 复用 chart；Kcloude 自定义规则用平台执行器 |
| Q4 | Support Bundle：Rancher v2.11.0 的实现属于 SUSE CSP adapter（已在 §7 不纳入）。降级为不纳入，还是做一个 Kcloude 自有的诊断包？ | 降级为不纳入；如需要诊断包，作为 Kcloude 自有功能另立 |
| Q5 | 平台备份的存储：默认本地目录 + 可选 S3（与 Rancher 相同），验收用 Docker 里的 MinIO。是否同意？ | 同意 |
| Q6 | P8 设计（§6.1）：新增 `kcloude-provisioning` 服务；`kcloude-agent` 增加节点引导模式；内置云驱动链接 Rancher 同源驱动库；不嵌入 CAPI；状态用 generation + 条件。是否认可？ | 认可后再出 P8 编码级设计（数据表、Plan 格式、状态机） |
| Q7 | P9 托管集群：自研控制器调云 SDK，不安装 operator chart。是否认可？ | 认可 |
| Q8 | P10 统一安装器放 `kcloude-workload`，Monitoring / Logging 的安装入口迁入，observability 的 `stacks` 路由改为委托。是否认可？ | 认可 |
| Q9 | 旧全局角色 `developer`、`viewer`、`standard-user`（与 Rancher `user` / `user-base` 重叠）是否下线？ | 下线，不迁移 |
| Q10 | 管理员访问下游集群也以本人身份 impersonation，平台为全局管理员在每个集群自动维护 cluster-admin 绑定。是否认可？ | 认可（与 Rancher 行为一致，审计可见真实用户） |
| Q11 | P8、P7 内部按子步骤提交（每次都过门禁），只在阶段末暂停。是否认可？ | 认可 |
| Q12 | API Token 改为「继承用户权限 + 可选集群范围」后，现有按角色授权的 Token 失效（决策：不迁移、直接废弃）。确认可接受？ | 确认 |
| Q13 | Rancher 156 个设置键中，仅对 Rancher 自身 UI 有意义的键（`ui-dashboard-*`、`ui-index`、`ui-path`、`api-ui-version`、`ui-extension*` 等）不纳入；品牌、横幅、Logo、链接类键由 Kcloude 前端以自身样式消费。是否认可？ | 认可 |
| Q14 | 矩阵 G01 写的「增加集群级 Repo」在 v2.11.0 源码里不存在（只有全局 `ClusterRepo` + `enabled` 开关 + `clustercatalogs-manage/view` 角色）。按源码只做全局仓库的启停与定时刷新，不新增集群级仓库？ | 按源码做；若你希望保留集群级仓库，它属于 Kcloude 自有功能，需单独标注 |

---

## 附：本计划与 `计划.md` 的差异点（需要知道的）

1. Support Bundle（J08）：`计划.md` §8 P7 第 5 条要求实现；按 v2.11.0 源码事实与 Q4 定稿为不纳入，`计划.md` 该条需同步删除。
2. `backups-manage`：矩阵列为 RoleTemplate；因 Kcloude 的平台备份是全局数据，本计划落为 GlobalRole（§5.1）。
3. 工作负载的「暂停/恢复」「回滚到指定版本」（矩阵 E01，阶段 P7）提前到 P4b 实现，因为发布管理改造（G05）依赖它们。
4. D26 的代码已在 P5 A2 完成，验收放在 P4b。
5. Kubewarden：release-v2.11 无此 chart，矩阵已标不纳入，`计划.md` §5 第 17 行与 §8 P10 的表述需同步去掉。
6. 集群级仓库（G01）：矩阵写「增加集群级 Repo」，但 v2.11.0 源码里没有这个类型（见 §4.5、Q14）。本计划改为全局仓库的 `enabled` 开关、定时刷新与两个 `clustercatalogs-*` 角色。
7. Fleet 强制同步：矩阵与 P5 之前的复核把「递增 `fleet.cattle.io/force-sync-generation` 注解」当作 Fleet 的做法；实际是 spec 字段 `forceSyncGeneration`，注解名只是 GitJob 的标签（见 §4.4）。现有 Kcloude 的 GitRepo `sync` 已经是 spec 字段，无需改。

---

## 13. 复核记录（v2.1，2026-12-27）

用户要求「再过一遍计划」。做法：把计划里尚未逐条对过源码的断言，直接到 Rancher v2.11.0、rancher-webhook v0.7.0、rancher-cis-operator、rancher-charts、rancher-dashboard 逐条核对。P7 与 P6/P8/P9/P10 两个调研子任务始终没有发回完成通知，以下结论全部来自直接读源码。

| # | 原计划写法 | 源码事实 | 处理 |
| --- | --- | --- | --- |
| 1 | CIS 有「立即扫描」动作，并新增 `clusterscans-manage` 角色 | Rancher 没有 `run` 动作：非周期扫描创建时跑一次，周期扫描到点后 operator 清空条件重跑；Rancher 没有内置 CIS 角色模板，chart 的 `cis-admin` 供 operator 用 | §5.2：去掉 `run`，「再次扫描」= 以同一 Profile 新建；权限由 cluster-owner 全权限覆盖 |
| 2 | 供给集群校验含「etcd 节点数为奇数且 ≤ 3」 | webhook `provisioning.cattle.io/v1/cluster/validator.go` 没有任何 etcd 规则，实际校验的是 Cloud Credential 访问权、集群名、dataDirectories、machine pool 名、PSACT、PDB、PriorityClass、systemAgentDataDirectory | §6.2 按实际校验项改写；etcd 约束归到表单与成员安全管理 |
| 3 | 节点驱动 `uiUrl` 域名需在白名单 | `whitelistDomains` 是驱动 UI 经 Rancher 白名单代理可访问的域名，不是对驱动 URL 的限制 | §6.2 改写 |
| 4 | 审计 `audit-log-maxage` 默认 30 | Rancher 默认 10；`audit-level` 默认 0 | §9.7 改为 10；级别默认值记为唯一一处有意保留的差异（Kcloude 默认 1，自有审计查询依赖） |
| 5 | RoleTemplate 补 `administrative` | v2.11.0 类型注释写明已废弃、不再使用 | §9.2：只保留字段 |
| 6 | 新增 `clustercatalogs-manage/view` 角色模板做集群级仓库启停 | Rancher 的 `enabled` 是全局开关；没有按集群的仓库权限，角色模板只是残留 | §4.5、§9.2：不新增角色，`catalog-manage` 对应 `clustercatalogs-manage` |
| 7 | `view-rancher-metrics` 列入要补的全局角色 | 它是 Rancher 自身指标的只读角色，Kcloude 没有对应物 | §9.2：不纳入 |
| 8 | 全局命名空间访问 = GlobalRole 规则含 `namespaces` | `globalnamespaceaccess` 是旧版 `members` 字段的处理，不是独立机制 | §9.2：改写为 `inheritedClusterRoles` 全集群生效 + 全局规则对命名空间级资源生效 |
| 9 | Feature 定级里 `imperative-api-extension`、`clean-stale-secrets` 要实现，`legacy` 不纳入 | 前两个是 Rancher 内部机制；`legacy` 在 v2.11.0 没有任何消费方；`multi-cluster-management`、`auth` 是核心能力不可关 | §9.5：重新分组 |
| 10 | 缺 C09、C10、C12 | `deleteNamespace` 只拦「经 K8s API 直接删除」以保护项目后端命名空间；Rancher 删除 Project **不删成员命名空间** | §9.4 补三行；矩阵 C09、C12 的处置需要改标 |
| 11 | 无 | EKS / GKE 的 kubeconfig 凭据是短生命周期 Token，Rancher 靠 `*-refresh` 周期续期 | §7 补「凭据续期」 |
| 12 | 无 | 供给集群就绪后需要接入平台 | §6.3 补：节点 Plan 附加清单里带现有 P2 的 Agent manifest，复用隧道 |
| 13 | 无 | Agent-only 集群给 Fleet 的 TokenRequest 凭据可能受集群最长有效期限制 | §4.4 补续期与验收 |

仍然只能「实现时核对」的项：AKS / EKS / GKE 配置全字段；webhook 27 条规则的逐条对照表；`restricted-admin` 的具体限制清单（v2.11.0 源码里只找到常量定义）；Fleet 补丁版可能新增的 GitRepo 字段。
