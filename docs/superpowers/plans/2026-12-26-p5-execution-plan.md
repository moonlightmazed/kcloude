# P5 可观测性与通知：续做并收尾 —— 执行计划

> 上级计划：`/Users/atap/Code/project/web/计划.md` §8「P5」、§13（节奏与环境规则）。
> 基线：Rancher v2.11.0（`4b8ab8c`）；Kcloude 分支 `rancher-v2.11-alignment`，起点 `ab4a0ec`。
> 前序计划：`docs/superpowers/plans/2026-12-25-p5-observability-alignment.md`（Task 1–10，代码已完成、未验收）。

## 1. 目标与边界

- 目标：把 P5 已写好但未验收的代码按 Rancher v2.11.0 的业务逻辑修正，并完成真实验收。
- 三条硬性要求不变：界面保持 Kcloude 风格；业务逻辑不同处以 Rancher 为准；Kcloude 独有功能保留。
- 处置表已定的两条：**告警本地评估引擎下线**；告警通知统一走 **PrometheusRule + Alertmanager（AlertmanagerConfig Receiver/Route）**。
- 节奏：本阶段结束时 质量门禁 → 提交 → 汇报 → 暂停等确认。阶段内不暂停。
- 新环境资源（在 OrbStack 集群里装 Kafka/邮箱接收器等辅助组件）执行前先向用户说明，再动手。

## 2. 本计划依据的调研结论（均为 v2.11.0 实际代码）

| # | 结论 | 出处 | 对本阶段的影响 |
| --- | --- | --- | --- |
| R1 | Rancher 安装多 chart 应用时逐个安装，卸载只卸**主 chart 的 release**；CRD chart release 保留，CRD 和用户自定义资源一并保留 | `pkg/catalogv2/helmop/operation.go:789-825`、`getUninstallArgs` | 卸载语义：只卸主 chart，不删命名空间，CRD 默认保留 |
| R2 | monitoring 的 CRD chart 自带 pre-delete Job，卸载它会 `kubectl delete -Rf` 清单内的 CRD；logging 的 CRD chart 是普通模板，Helm 卸载不删 CRD | `charts/rancher-monitoring-crd/106.0.0+…/templates/jobs.yaml`、`charts/rancher-logging-crd/…/templates/` | 「删除 CRD」必须做成独立的显式操作，并按 chart 清单精确删除 |
| R3 | `customresourcecleanup.apiextensions.k8s.io` 是 apiserver 加在 **CR** 上的 finalizer，不是 CRD 上的 | k8s apiextensions-apiserver | 现有 `prepareObservabilityCRDUninstall` 是空操作，删除 |
| R4 | chart 默认 `alertmanagerConfigSelector: {}` 且 `alertmanagerConfigNamespaceSelector: {}`；operator 默认 `OnNamespace` 策略：AlertmanagerConfig 只接收**所在命名空间**的告警；chart 默认根路由 receiver 为 `null` | chart `templates/alertmanager/alertmanager.yaml:67-75`、`values.yaml:964-1000` | Project 级通知 = 命名空间内的 AlertmanagerConfig；集群级默认通知 = chart 值 `alertmanager.config` |
| R5 | Dashboard 的 Receiver 表单只支持 email / slack / webhook / pagerduty / opsgenie；webhook 额外提供 MS Teams、阿里云短信两个预设地址，依赖 `rancher-alerting-drivers` chart（prom2teams、sachet） | `shell/edit/monitoring.coreos.com.receiver/types/`、`webhook.add.vue`、`charts/rancher-alerting-drivers/106.0.0` | 通知渠道按这 5 类 + 2 个驱动预设实现 |
| R6 | Dashboard 没有 Silence 管理页；静默在 Alertmanager UI 完成 | `shell/pages/c/_cluster/monitoring/` | Kcloude 的静默页是自有便利功能，保留，但只创建真实 Alertmanager Silence |
| R7 | v2.11 的 `cluster-member` 不继承 K8s admin/view；监控 CR 读写由 chart 自带的聚合角色 `monitoring-admin`/`-edit`/`-view` 提供；查看监控 UI 需要单独的 “View Monitoring”（`monitoring-ui-view`，非默认）角色 | `pkg/data/management/role_data.go:126-140,363-365`、chart `templates/rancher-monitoring/clusterrole.yaml`、`templates/prometheus-operator/aggregate-clusterroles.yaml` | Kcloude 侧：cluster-member 给只读；新增 `monitoring-ui-view` 角色模板；下游沿用 chart 聚合角色 |
| R8 | 当前 Kcloude 把 `cluster-member`、`read-only` 映射为下游 K8s `view`，`project-member` 映射为 `edit`，`project-owner` 映射为 `admin` | `services/auth/cmd/server/downstream_rbac.go:66-83` | chart 装好后，下游读写权限自动成立；只需修正平台层授权 |

## 3. 设计决策（与 `计划.md` §8 P5 文字的对应与细化）

| `计划.md` 表述 | 本计划的落地方式 |
| --- | --- |
| 卸载：只卸载 Helm release 拥有的资源；不删除整个命名空间；只处理本平台安装的 CRD | 只卸主 chart release + 清理带 `kcloude.io/managed=true` 的 Kcloude 自建对象；命名空间保留；**CRD chart 默认保留**（与 Rancher 一致）；另设显式操作「删除 CRD」，只删该 chart 清单里的 CRD，卡住的 CR 才去 finalizer |
| 告警：下线本地评估引擎，规则与通知统一走 PrometheusRule + Receiver/Route | 删除本地评估引擎、DB 规则表、Kafka 告警消费者、`sync/unsync/test` 动作；规则 = PrometheusRule（已有 live CRUD + 新增表单）；通知 = AlertmanagerConfig（Receiver/Route 表单）；集群级默认通知 = `alertmanager.config` |
| 静默：统一为 Alertmanager Silence；平台事件与告警事件分开展示 | 只保留真实 Silence；去掉「全局事件本地静默」分支；事件中心（K8s Events）与告警事件继续分页 |
| 外部 `PROMETHEUS_URL`：降为可选回退 | 集群内 Monitoring 优先；未安装且配置了 `PROMETHEUS_URL` 才走外部；都没有返回 412 与明确原因 |
| RBAC：按 Rancher 聚合角色规则核对读权限 | cluster-member 增加监控只读；新增 `monitoring-ui-view`；安装/卸载改为 RBAC 判定（cluster-owner 可操作，不再限全局管理员）；删除 CRD 需 `delete` |
| （计划外，H12）Grafana 入口 | 网关新增 `/v1/grafana/*path` 公开代理（沿用 `/v1/pod-terminal` 的「票据换会话」模式）→ 观测服务校验 cookie 后以调用者身份代理到 Grafana；安装时写入 Grafana `root_url` |
| （计划外，E14）Pod 资源指标 | 启用 `prometheus-adapter`（Rancher 默认带 `custom.metrics.k8s.io`；`metrics.k8s.io` 来自集群自身 metrics-server，与 Rancher 一致）；安装后现有 Pod 指标读取自然可用，验收确认 |

旧数据：`observability_alert_rules` 按已确认决策「不迁移，直接废弃」处理。

## 4. 任务清单

### A. 基础修复（先行，其余任务都依赖）

- **A1 B16 默认拒绝**：`services/auth/internal/rbac/permission.go` 增加已知模块登记表
  （auth, cluster, config, delivery, fleet, k8s, network, observability, operation, ops, overview, security, storage, system, workload）；
  `resourceScope` 对未登记模块返回 `ScopeUnknown`，`authorize.go` 对未知权限直接拒绝并给出原因。
  新增单测：未登记模块被拒；已登记模块行为不变。
- **A2 D26 清理清单**：`services/cluster/cmd/server/cleanup_p2.go` 的 `cleanupServiceURLs()` 加入 `SVC_FLEET`(9012)、`SVC_SYSTEM`(9011)。
  执行时先确认 fleet / system 服务的 `/internal/cleanup-cluster`（crud 框架通用处理）对这些服务的数据是安全的；更新单测。

### B. 组件安装/卸载（H01、H11、H08、H12）

- **B1 卸载语义**（`services/observability/cmd/server/helm.go` `uninstallObservabilityComponent`）：
  1. 只卸载主 chart release，`Wait=true`。
  2. 删除 Kcloude 自建对象：ClusterRole `kcloude-monitoring-ui-access`；ClusterOutput `kcloude-kafka`、ClusterFlow `kcloude-all-logs`（均需带 `kcloude.io/managed=true` 才删）。
  3. 主 chart 自建的 `rancher-monitoring-prometheus`、`rancher-monitoring-alertmanager` CR 若卡在 Terminating，等待后去掉这两个 CR 的 finalizer。
  4. 不删除命名空间，不再因命名空间非空报错。
  删除 `ensureObservabilityNamespaceEmpty`、`prepareObservabilityCRDUninstall`、`removeCRDCleanupFinalizer`。
- **B2 显式「删除 CRD」**：新增 `POST /api/observability/stacks/remove-crds`（权限 `monitoringstacks` / `delete` / `ScopeCluster`）：
  先要求主 chart 已卸载；读取 CRD release 内容得到 CRD 清单；卸载 release；仅对清单内的 CRD 执行「删除 → 等待 → 卡住则去掉其 CR 的 finalizer → 再等待」；超时返回明确错误。前端二次确认并说明会删除全部规则/流水线等自定义资源。
- **B3 组件状态**（`stack.go` `queryComponentStatus`）：`installed` = 主 release 存在且为 deployed；新增 `crdsInstalled`、`releaseStatus`；卸载后界面显示「未安装（CRD 保留）」。
- **B4 安装/卸载权限**：`observabilityStackActionHandler` 去掉 `IsAdminRequest`，交给网关 RBAC。
- **B5 Grafana 入口**：观测服务新增 `POST /api/observability/grafana/ticket` 与 `/v1/grafana/:cluster/*path`；
  网关注册 `h.Any("/v1/grafana/*path", gw.publicProxy(gw.Services["observability"]))`；
  安装时按集群名写入 Grafana `root_url`（集群名做 URL 安全处理）。

### C. 告警对齐（H04–H07）

- **C1 下线本地评估引擎**：删除 `pipeline.go` 中评估/测试/通知相关函数；`main.go` 的 `alert-rules` 资源与全部钩子、动作；
  Kafka 告警消费者 `consumeAlertEvent`（`KCLOUDE_ALERT_TOPIC`）；`monitoring_resources.go` 的 `sync/unsync` 与 `prepare*/shouldSkip*`；
  `alertmanager.go` 的 `notifyAlertmanagerEvent`、`alertNotificationContent` 及轮询里的通知回调；`silenceEventWithCreator` 的「全局」本地静默分支。
  `gen-seed.mjs` 去掉 `observability_alert_rules`。日志采集相关函数保留。
- **C2 告警规则 = PrometheusRule**：保留 live CRUD；新增 Kcloude 风格表单（名称、命名空间、规则组、规则列表：alert/record、expr、for、labels、annotations）+ YAML 编辑；CRD 缺失返回 412。
- **C3 通知 = AlertmanagerConfig**：保留 live CRUD；新增表单——Receiver（名称 + email/slack/webhook/pagerduty/opsgenie）与 Route（receiver、group_by、group_wait、group_interval、repeat_interval、matchers）；页面注明「只处理所在命名空间的告警」。
- **C4 集群级默认通知**：安装参数与组件卡片「编辑默认通知」→ 以 helm upgrade 写入 `alertmanager.config`。
- **C5 静默**：只保留真实 Silence；`alert-events` 的 `silence` 动作对无集群的事件返回 400。
- **C6 告警事件**：`observability_alert_events` 保留为「Alertmanager 告警历史」自有视图；`ack`、`related-logs` 保留；去掉通知副作用。
- **C7 rancher-alerting-drivers**：作为可选组件接入 stacks（版本 106.0.0）；Receiver 的 webhook 表单在驱动已安装时提供 MS Teams / 阿里云短信预设地址。

### D. 查询与权限（H02、H03、E14、PROMETHEUS_URL）

- **D1 Prometheus 访问顺序**（`monitoring_query.go` `prometheusAPIRequest`、`monitoringOverviewWithClients`）：集群内优先 → 外部回退 → 412。
- **D2 受限用户指标**：Project 受限用户的 CPU/内存/Pod 数改用命名空间限定查询；节点/磁盘/网络等集群级指标返回 `null`，并带 `restricted: true` 与 `unavailable` 列表；`promQLScalarValue` 区分「无数据」与 0。
- **D3 RBAC**：`cluster-member` 增加监控只读；新增 RoleTemplate `monitoring-ui-view`（`kubernetesRoleForTemplate` 映射到 `view`）；权限映射补 `grafana`、`remove-crds`。
- **D4 Pod 资源指标**：`monitoringChartValues` 启用 `prometheus-adapter`；监控查询增加 namespace/pod 过滤参数。
- **D5 显式错误**：所有 live CR 路由在 CRD 缺失时统一返回 412「组件未安装」（含 `logging-instances`）。

### E. 前端与文档

- **E1 前端**（`apps/web/src/pages/observability.jsx`、`src/api/observability.js`、`Settings.jsx`）：
  告警页改为「规则 / 通知配置 / 静默 / 告警事件」；组件卡片：卸载提示、删除 CRD 二次确认、编辑默认通知、打开 Grafana；受限用户显示「—」与原因。保持 Kcloude 风格。
- **E2 Task 10 文档**：`.env.example`（`OBSERVABILITY_CHART_BASE_URL`、`LOGGING_KAFKA_BROKERS`、`ALERTMANAGER_POLL_INTERVAL`、`SMS_WEBHOOK_URL`；去掉已不用的 `KCLOUDE_ALERT_TOPIC`）；
  `docs/ARCHITECTURE.md`、`scripts/README.md`；`RANCHER_BUSINESS_ALIGNMENT_PLAN.md` 增加「8.0 当前实施进度」；
  差距矩阵更新 B16、D26、E14、H01–H12；`计划.md` §3/§8 状态。

### F. 门禁、验收、收尾

- **F1 质量门禁**：`bash scripts/build-all.sh`、`bash scripts/test-all.sh`、`cd apps/web && npm run build`。在 A+B、C+D、E 三个检查点各跑一次。
- **F2 OrbStack 真实验收**（逐条记录结果）：
  1. 安装 Monitoring / Logging：状态、组件就绪、chart 聚合角色存在、`custom.metrics.k8s.io` 可用（`metrics.k8s.io` 取决于集群自身 metrics-server）。
  2. 升级一次（重新安装同版本）成功。
  3. 查询指标：管理员全量；Project 受限用户只看到 Project 内数据，集群级指标为「—」并带原因。
  4. Project 受限用户越权访问返回 403 或带原因的不可用。
  5. 告警链路：建规则 → 触发 → Prometheus → Alertmanager → 告警事件 → Receiver（webhook 指向集群内接收器；邮件指向集群内邮箱接收器）→ 静默生效 → 恢复后事件只记录一次。
  6. 日志链路：测试 Pod 日志 → 采集 → 日志中心可按集群/Pod/关键字/时间范围检索；停 ES 回退 MySQL。
  7. Kcloude 系统通知渠道（非告警）：webhook / 邮箱真实发送；未配置渠道返回明确错误；审计无明文密钥。
  8. 卸载：命名空间保留、用户自定义资源与 CRD 保留、Kcloude 自建对象已清理；「删除 CRD」按预期只删清单内 CRD。
  9. Grafana 入口可打开；cluster-member 可读监控；非 cluster-owner 不能安装/卸载。
- **F3 收尾**：删除 `p5-obs-test` 及验收期间创建的辅助资源；卸载行为修复后在 OrbStack 复验一次。

## 5. 执行顺序

A → B1–B4 → C1 → C2–C6 → D → B5 + C7 → E1 → F1（门禁）→ F2（验收）→ E2（文档）→ F3（清理）→ 提交 → 汇报 → 暂停。

C1 放在 B 之后、C2 之前：先让卸载安全，再移除引擎，避免在旧引擎仍依赖表结构时改动。

## 6. 验收边界与风险

- 云节点、短信、企业微信/钉钉等需要真实凭据的渠道：无真实环境，只做代码 + 单测，界面与文档标注「未真实验收」。
- 镜像拉取：CRD chart 固定使用 `rancher/shell:v0.2.1`，主 chart 的 webhook 任务用 `rancher/kuberlr-kubectl`。本机拉取失败时先停下来说明，再决定是否补镜像仓库参数。
- 外部 Prometheus（`PROMETHEUS_URL`）没有集群标签：受限用户只能拿到带命名空间标签且在其 Project 内的序列，其余为「—」。
- AlertmanagerConfig 只处理所在命名空间的告警（operator 默认策略，与 Rancher 一致）；节点级等无命名空间标签的告警走集群级默认通知（`alertmanager.config`）。
- 旧表 `observability_alert_rules` 在已有数据库中不会被自动删除（无迁移机制），文档注明可手工清理。

## 7. 不在本阶段

- 通用 chart 安装选项表单、系统 charts 仓库 → P10。
- CIS 扫描失败告警（H13）、应用内用户通知中心（H14）→ P6 / P7。
- HPA 本地评估下线、`cleanupServiceURLs` 之外的应用/GitOps 收尾 → P4b。
