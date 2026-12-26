# P5 Observability and Notifications Alignment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 按 Rancher v2.11 业务语义完成 Kcloude 的可观测性 P5：真实部署或接入 Prometheus/Grafana/Alertmanager 与 Logging Operator，提供指标查询、监控 Dashboard、告警规则与事件闭环、多通知渠道、Flow/Output 日志链路和 Kubernetes 事件中心，同时保留 Kcloude 页面风格、原有告警规则及 ES/MySQL 回退能力。

**Architecture:** 扩展 `kcloude-observability`（9007）作为可观测性业务服务：通过 Helm SDK 安装 Rancher v2.11 对应的 monitoring/logging chart，通过 client-go dynamic/typed/impersonation 访问真实 CRD、Prometheus、Alertmanager 和 Events；MySQL 仅保存 Kcloude 自有规则、告警事件、日志与查询缓存，不伪造组件状态。`kcloude-system` 负责真实通知发送、重试和审计，`kcloude-auth`/Gateway 负责 RBAC 与 Project 命名空间范围，前端只使用 Kcloude 自己的 Ant Design 页面。

**Tech Stack:** Go 1.26、Hertz、client-go v0.37、Helm SDK v3.22.2、Rancher monitoring chart `106.0.0+up66.7.1-rancher.2`、Rancher logging chart `106.0.0+up4.10.0-rancher.1`、MySQL 8、Redis、Kafka、Elasticsearch 兼容接口、React/Vite/Ant Design。

**Spec:** [Rancher Business Alignment Plan](../../RANCHER_BUSINESS_ALIGNMENT_PLAN.md) §8；差异清单 [Feature Gap Analysis](../../RANCHER_FEATURE_GAP_ANALYSIS.md) H01-H09；Rancher 源码基线 `v2.11.0`。

## Global Constraints

- 业务语义以 Rancher v2.11 为准，代码实现可以不同；Kcloude 已有而 Rancher 没有的功能保持可用。
- UI 必须保持 Kcloude 自己的 Ant Design 风格，不复制 Rancher UI，不嵌入 Rancher 管理页面。
- 仅支持导入现有集群；不实现创建集群或云厂商 Node Pool。
- Prometheus、Grafana、Alertmanager、Logging Operator、CRD、Pod、Deployment、Silence、事件与日志采集状态必须以真实 Kubernetes/外部系统为事实源；MySQL 不得伪造 `Ready` 或成功状态。
- 所有用户触发的 Kubernetes 操作必须走 `ClientsForClusterFromContext` impersonation；平台后台安装/轮询任务可使用受限服务身份并记录原因。
- 集群白名单、Project 命名空间范围和 workspace/project 绑定继续由 Gateway/Auth RBAC 执行；下游 Kubernetes RBAC 是最终权限边界。
- 告警事件、日志和 Kubernetes Events 对 Project 受限用户只能返回其绑定命名空间中的数据；Prometheus 查询只返回带允许 `namespace` 标签的时间序列。
- 保留 Kcloude 自有 `alert-rules`、`alert-events`、`logs` 表功能、`PROMETHEUS_URL` 外部接入模式及 ES 不可用时回退 MySQL 的行为。
- 新功能按 TDD 先写失败测试再实现；每个任务完成后运行对应 Go 测试和模块全量测试。
- 最终必须通过 `scripts/test-all.sh`、`scripts/build-all.sh`、前端 `npm run build`、`git diff --check`、`node --check backend/deploy/scripts/gen-seed.mjs` 和 OrbStack 真实 E2E。
- 所有临时 MySQL 库、Namespace、CRD、chart、Kafka/ES 测试进程、端口、Pod、服务和测试用户必须清理。

## Review Focus

1. 用户只拥有某个 Project 时，通过查询 API、告警事件、日志、Events、CRD 列表或直接修改 `namespace` 参数访问其他命名空间，都应得到空结果或 403，不能仅依赖前端隐藏。
2. Monitoring/Logging chart 未安装、CRD 缺失、Prometheus/Alertmanager 不可达或集群断开时，全部 status/detail/query API 必须返回明确的未安装/依赖错误，不能返回伪造 Ready 或 `0` 成功值。
3. Alertmanager 中已静默、已抑制、恢复以及长时间消失的告警必须正确映射事件状态并在恢复时只发送一次恢复通知；本地 evaluator 与 Prometheus 同步规则不得重复产生同一轮通知。
4. 日志采集器发送的 Fluentd/Kafka JSON 包含 `kubernetes.namespace_name/pod_name`、`message`、`@timestamp` 时，必须归一化为 Kcloude 日志字段并可按集群/Pod/命名空间/关键字/时间范围检索；ES 故障时同一批 Kafka 日志仍可从 MySQL 查到。
5. 通知目标中的 Webhook token、Slack/企业微信 URL、PagerDuty routing key、SMTP 密码和 SMS webhook 凭据不能出现在审计详情、错误响应或服务日志中；失败的 429/5xx 通知必须真实重试且成功/失败均有审计。

---

### Task 1: 可观测性组件真实安装、状态与默认采集接线

**Files:**
- Create: `kcloude-observability/cmd/server/stack.go`
- Create: `kcloude-observability/cmd/server/helm.go`
- Create: `kcloude-observability/cmd/server/stack_test.go`
- Modify: `kcloude-observability/cmd/server/main.go`
- Modify: `kcloude-observability/go.mod`、`kcloude-observability/go.sum`
- Modify: `go.work.sum`（仅依赖同步产生的必要变更）

**Interfaces:**
- Consumes: `kcloude-common/k8s.ClientsForClusterFromContext`；`kcloude-common/netguard.SafeHTTPClient`；`kcloude-common/config`；`kcloude-common/crud` 路由；`kcloude-common/response`；`kcloude-common/middleware`。
- Produces:
  - `const monitoringChartVersion = "106.0.0+up66.7.1-rancher.2"`、`loggingChartVersion = "106.0.0+up4.10.0-rancher.1"`。
  - `type chartSpec struct { Name, Version, URL, Namespace string }`。
  - `observabilityChartSpecs(component string) ([]chartSpec, error)`，`component` 仅接受 `monitoring`、`logging`；别名 `all` 由调用方拆成两个组件。
  - `monitoringChartValues() map[string]any`、`loggingChartValues() map[string]any`。
  - `installObservabilityComponent(ctx context.Context, cluster, component, version string) error`、`uninstallObservabilityComponent(ctx context.Context, cluster, component string) error`。
  - `queryObservabilityStacks(ctx context.Context, cluster string) (map[string]any, error)`，返回 `monitoring`/`logging` 两项真实状态，字段至少包含 `component/version/installed/ready/crds/deployments/workloads/ingestConfigured/error`。
  - `ensureMonitoringUIViewAccess(ctx context.Context, clients *kubeclient.Clients) error`：在目标集群维护带 `rbac.authorization.k8s.io/aggregate-to-view=true`、`aggregate-to-edit=true` 的 `kcloude-monitoring-ui-access` ClusterRole，仅授权 monitoring 命名空间内 Prometheus/Alertmanager/Grafana 的 `services/proxy` 与指定 endpoints 列表。
  - `configureLoggingPipeline(ctx context.Context, clients *kubeclient.Clients, cluster string) error`：若 `LOGGING_KAFKA_BROKERS` 已配置，维护 `cattle-logging-system` 中 `kcloude-kafka` ClusterOutput 与 `kcloude-all-logs` ClusterFlow，Kafka topic 为 `KCLOUDE_LOG_TOPIC`（默认 `kcloudde.logs`），Flow 添加 `cluster` 静态字段，并让所有 Pod 日志进入该输出；若未配置则不创建假 Output，状态返回 `ingestConfigured=false`。
  - HTTP 路由：
    - `GET /api/observability/stacks?cluster=...` -> 全部组件真实状态。
    - `POST /api/observability/stacks/install` body `{cluster, component: "monitoring"|"logging"|"all", version?}` -> 异步启动安装，立即返回 `Pending`。
    - `POST /api/observability/stacks/uninstall` body `{cluster, component}` -> 异步卸载。

- [x] **Step 1: 写失败测试**
  - `TestObservabilityChartSpecsPinRancherV211Versions` 断言 monitoring CRD/main 版本均为 `106.0.0+up66.7.1-rancher.2`，logging CRD/main 版本均为 `106.0.0+up4.10.0-rancher.1`，URL 指向 `https://charts.rancher.io/assets/...`，未知组件返回错误。
  - `TestObservabilityChartValuesUseKcloudeMinimalHAProfile` 断言 monitoring values 关闭 `prometheus-adapter/thanosRuler/windowsMonitoring`、Prometheus 使用 30s scrape/15s evaluation/单副本并设置 resources；logging values 启用 Logging CR、`controlNamespace=cattle-logging-system`、`disablePvc=true`。
  - `TestQueryObservabilityStacksUsesRealCRDsAndWorkloads` 用 fake typed/dynamic discovery 替身验证：无 CRD/Deployment 时 `installed=false, ready=false`；仅有 Deployment 但不 Ready 时 `ready=false`；CRD、Deployment、StatefulSet/DaemonSet 全 Ready 时 `ready=true`，且状态不来自 MySQL。
  - `TestMonitoringUIAccessClusterRoleIsAggregatedAndResourceNameScoped` 断言 ClusterRole 同时带 view/edit aggregation label，规则仅包含三个 monitoring service proxy 资源名和三个 endpoints 资源名。
  - `TestConfigureLoggingPipelineCreatesRealKafkaFlowAndOutput` 断言 ClusterOutput brokers 来自 `LOGGING_KAFKA_BROKERS`、topic 来自 `KCLOUDE_LOG_TOPIC`，ClusterFlow `globalOutputRefs=["kcloude-kafka"]`（ClusterFlow 引用 ClusterOutput 的 Rancher Logging 字段）且 `record_transformer.records[0].cluster == cluster`；未配置 brokers 时不调用写操作。
- [x] **Step 2: 运行 `go test ./cmd/server -run 'TestObservabilityChart|TestQueryObservabilityStacks|TestMonitoringUIAccess|TestConfigureLogging' -count=1`，确认测试因函数缺失失败。**
- [x] **Step 3: 实现 Helm 安装器、状态查询与路由**
  - 从 Rancher charts 下载 `.tgz`，用 `loader.LoadArchive` 解析并以 Helm Secret driver 安装/升级；monitoring 先 `rancher-monitoring-crd` 后 `rancher-monitoring`，logging 先 `rancher-logging-crd` 后 `rancher-logging`。安装等待超时 10 分钟，版本不匹配时在修改集群前返回错误。
  - 异步任务以 `cluster + component` 为键互斥，开始的用户请求校验集群可访问并把身份写入后台 context；返回 `Pending`，任务结束后内存状态变为 `Succeeded/Failed`，但 `status` 始终重新读取真实集群，不把内存成功当事实。
  - 安装 monitoring 后调用 `ensureMonitoringUIViewAccess`；安装 logging 后调用 `configureLoggingPipeline`，若 pipeline 配置失败则任务记为 `Failed`，不报告安装成功。
  - `queryObservabilityStacks` 通过 discovery 检查 monitoring 六类 CRD（`prometheuses,alertmanagers,prometheusrules,servicemonitors,podmonitors,alertmanagerconfigs`）和 logging 五类 CRD（`loggings,flows,clusterflows,outputs,clusteroutputs`），读取 `cattle-monitoring-system`/`cattle-logging-system` 的 Deployment、StatefulSet、DaemonSet ready 数，读取 release Secret 版本，返回真实错误字段。
  - 卸载时先卸载主 chart，再卸载 CRD chart，最后仅删除该组件空系统 Namespace；删除前读取/处理 chart 安装产生且仅由 Kcloude 管理的资源，遇到真实错误返回 Failed。
- [x] **Step 4: 运行同一测试命令期望 PASS；再运行 `go test ./... -count=1` 和 `GOTOOLCHAIN=local go mod tidy` 检查依赖。**
- [ ] **Step 5: 暂不提交，继续后续任务。**

### Task 2: Prometheus query/range API 与 Kcloude 自有监控 Dashboard 数据

**Files:**
- Create: `kcloude-observability/cmd/server/monitoring_query.go`
- Create: `kcloude-observability/cmd/server/monitoring_query_test.go`
- Modify: `kcloude-observability/cmd/server/pipeline.go`（仅抽出可复用 Prometheus HTTP/时间解析辅助，不破坏原评估器）
- Modify: `kcloude-observability/cmd/server/main.go`

**Interfaces:**
- Consumes: Task 1 的 stack 状态和 `kcloude-common/k8s.Clients`；现有 `prometheusHTTPClient`、`PROMETHEUS_URL` 外部接入模式。
- Produces:
  - `type promQLResult struct { ResultType string; Series []promSeries; RangeSeries []promRangeSeries; Scalar *float64 }`，`promRangeSeries` 含 `Labels map[string]string`、`Values [][2]any`。
  - `queryKubernetesPrometheus(ctx context.Context, clients *kubeclient.Clients, path string, params map[string]string) ([]byte, error)`：通过 core/v1 Service proxy 访问 `cattle-monitoring-system/rancher-monitoring-prometheus:9090`，保留 impersonation；当外部 `PROMETHEUS_URL` 配置时仅作为外部接入 fallback。
  - `prometheusQuery(ctx, clients, expr string, at time.Time) (promQLResult, error)`、`prometheusQueryRange(ctx, clients, expr string, start, end time.Time, step time.Duration) (promQLResult, error)`。
  - `filterPrometheusResultForNamespaces(result promQLResult, allowed map[string]bool, restricted bool) promQLResult`：受限用户仅保留 `namespace` 标签在允许集合中的序列，丢弃无 namespace 标签的聚合序列。
  - `monitoringOverview(ctx, cluster string, rangeRaw string, namespaces map[string]bool, restricted bool) (map[string]any, error)`：真实查询节点 CPU/内存/磁盘/网络、`kube_node_info`、`kube_pod_info`、namespace CPU/内存和 workload/pod 指标，返回 KPI、sparkline、namespace Top 5、workload 列表和 `components` 状态。
  - HTTP 路由：
    - `GET /api/observability/monitoring/query?cluster=&query=&time=`
    - `GET /api/observability/monitoring/query_range?cluster=&query=&start=&end=&step=`
    - `GET /api/observability/monitoring/overview?cluster=&range=1h|6h|24h`

- [x] **Step 1: 写失败测试**
  - `TestPrometheusQueryRangeParsesMatrixAndScalar` 用注入的 `prometheusHTTPClient` 响应验证 vector/matrix/scalar 解析、RFC3339 与 Unix 时间参数、非成功 status 返回错误。
  - `TestFilterPrometheusResultForNamespacesDropsUnscopedAggregates` 断言受限用户只保留 `namespace="team-a"` 的序列，丢弃 `team-b` 和没有 namespace 的聚合序列；非受限用户结果不变。
  - `TestMonitoringOverviewUsesRealNodeNamespaceAndWorkloadQueries` 用 mock transport 记录 Prometheus 请求，断言 overview 查询包含 `node_cpu_seconds_total`、`node_memory_MemAvailable_bytes`、`kube_pod_info`、`container_cpu_usage_seconds_total`、`namespace` 分组，并将真实返回值映射到 KPI/namespace/workload，不写假数据。
  - `TestMonitoringQueryRejectsMissingOrInvalidTimeRange` 断言缺失 `cluster`、非法 `range`、超过 24h 的自定义区间和无效 PromQL 响应返回明确 400/502，不泄露底层 URL 凭据。
- [x] **Step 2: 运行 `go test ./cmd/server -run 'TestPrometheusQuery|TestFilterPrometheus|TestMonitoringOverview|TestMonitoringQuery' -count=1`，期望失败。**
- [x] **Step 3: 实现查询客户端、时间解析和 overview**
  - 统一使用 `/api/v1/query` 与 `/api/v1/query_range`；Kubernetes proxy 请求使用 `Services(monitoringNamespace).ProxyGet("http", "rancher-monitoring-prometheus", "9090", path, params).DoRaw(ctx)`，错误映射保留 401/403/404。
  - `range` 支持 `1h/6h/24h`，默认 1h；start/end 支持 RFC3339 和 Unix 秒，`step` 使用 Go duration 或秒；限制区间不超过 7 天，防止滥用。
  - 节点查询优先 `node_cpu_seconds_total{mode="idle"}`、`node_memory_MemAvailable_bytes`、`node_filesystem_avail_bytes`、`node_network_receive_bytes_total`；namespace/workload 查询使用 `container_cpu_usage_seconds_total`、`container_memory_working_set_bytes`，查询结果按 namespace 范围过滤。
  - overview 对关键 KPI 同时请求 instant 值与 range sparkline；Prometheus 不可达或未安装时返回明确依赖错误，不返回伪 0 成功。
- [x] **Step 4: 运行同一测试命令期望 PASS；运行 `go test ./... -count=1`。**
- [ ] **Step 5: 暂不提交。**

### Task 3: 监控 CRD 真实 API 与 Kcloude 自有告警规则同步

**Files:**
- Create: `kcloude-observability/cmd/server/monitoring_resources.go`
- Create: `kcloude-observability/cmd/server/monitoring_resources_test.go`
- Modify: `kcloude-observability/cmd/server/main.go`
- Modify: `kcloude-observability/cmd/server/pipeline.go`（评估器跳过已同步到 Prometheus 的规则）

**Interfaces:**
- Consumes: `k8s.RegisterLiveResource`、`k8s.LiveResourceConfig`、Task 1 stack 状态、Task 2 Prometheus 查询。
- Produces:
  - GVR：`monitoring.coreos.com/v1` 的 `prometheusrules`、`servicemonitors`、`podmonitors`；`monitoring.coreos.com/v1alpha1` 的 `alertmanagerconfigs`。
  - 路由 `/api/observability/prometheus-rules`、`service-monitors`、`pod-monitors`、`alertmanager-configs`，均为 namespaced，list/get/create/update/delete 使用用户 impersonation；list 接受 `cluster`、`namespace`，并继承 Kcloude Project 命名空间范围。
  - `validateMonitoringRuleRequest(object *unstructured.Unstructured) error`：PrometheusRule 必须有非空 `spec.groups[]`、每组有 `name/rules`、规则至少有 `alert` 或 `record` 与 `expr`；ServiceMonitor/PodMonitor 必须有非空 selector 与至少一个 endpoint；AlertmanagerConfig 必须有至少一个 receiver，receiver 必须有 name。
  - `alertRuleToPrometheusRule(rule map[string]any) (*unstructured.Unstructured, error)`：将 `observability_alert_rules` 转为 `cattle-monitoring-system` 中的 PrometheusRule，名称 `kcloude-<sha1(cluster/name)>`，`for` 使用 `parseAlertFor` 输出的 Go duration，labels 写入 `severity`、`kcloude_rule`、可选 `namespace` 和 `cluster`；集群规则要求表达式显式包含集群标签 matcher，否则返回错误说明无法安全按集群隔离。
  - `syncAlertRuleToKubernetes(ctx context.Context, clients *kubeclient.Clients, rule map[string]any) (map[string]any, error)`、`deleteAlertRuleFromKubernetes(...)`。
  - `alert-rules` 新增字段 `namespace`、`engine`（`kcloude`/`prometheus`）、`prometheusRuleName`、`prometheusNamespace`、`syncedAt`、`prometheusStatus`；新增动作 `sync`（创建/更新真实 PrometheusRule 并把 engine 更新为 `prometheus`）和 `unsync`（删除真实 PrometheusRule 并恢复 `engine=kcloude`）。

- [x] **Step 1: 写失败测试**
  - `TestValidateMonitoringCRDs` 表驱动覆盖合法/非法 PrometheusRule、空 group、无 expr、空 ServiceMonitor selector/endpoints、空 AlertmanagerConfig receiver。
  - `TestAlertRuleToPrometheusRuleUsesRealDurationLabelsAndHashedName` 断言中文 `5 分钟` 转为 `5m`，名称基于 cluster/name 稳定哈希，labels 包含 severity/cluster/namespace，且不同集群/同名规则生成不同资源。
  - `TestAlertRuleSyncRejectsUnscopedClusterExpression` 断言 cluster=`local`、expr=`up` 时拒绝同步；expr=`up{cluster="local"} == 1` 时生成合法规则。
  - `TestSyncAlertRuleCreatesAndUpdatesRealPrometheusRule` 用 dynamic/fake 验证首次 create、二次 update 幂等且保留 resourceVersion，删除后 get NotFound。
  - `TestEvaluateAlertRulesSkipsPrometheusEngineRules` 用 SQL mock 或临时测试库验证 `engine=prometheus` 规则不被本地 evaluator 重复评估。
- [x] **Step 2: 运行 `go test ./cmd/server -run 'TestValidateMonitoringCRDs|TestAlertRuleToPrometheusRule|TestAlertRuleSync|TestSyncAlertRule|TestEvaluateAlertRulesSkips' -count=1`，期望失败。**
- [x] **Step 3: 注册四个 live CRD 资源并实现规则同步动作**
  - 通过 `RegisterLiveResource` 注册 CRD，向 `WriteGuard` 注入校验，所有写请求保留 `k8s.RegisterLiveResource` 的 impersonation、ProtectedNamespace 和 audited write 行为。
  - `alert-rules` 的 `BeforeCreate/BeforeUpdate` 保持现有本地规则校验，不强制监控已安装；`sync` 动作才写真实 CRD，缺少 monitoring 或 CRD 未安装时返回明确依赖错误。`unsync` 先删除真实资源再更新本地行。
  - 评估器循环读取规则时跳过 `engine=prometheus` 或 `prometheusRuleName != ""` 的规则，避免与 Prometheus 重复通知；`sync` 更新行时写入 `engine=prometheus`、`prometheusRuleName/Namespace/syncedAt`。
  - PrometheusRule 名称不得覆盖非 Kcloude 标签规则：更新/删除前检查 `metadata.labels["kcloude.io/managed"]="true"`，否则拒绝。
- [x] **Step 4: 运行同一测试命令期望 PASS；运行 `go test ./... -count=1`。**
- [ ] **Step 5: 暂不提交。**

### Task 4: Alertmanager Alerts/Silence/Receiver 真实集成与恢复事件闭环

**Files:**
- Create: `kcloude-observability/cmd/server/alertmanager.go`
- Create: `kcloude-observability/cmd/server/alertmanager_test.go`
- Modify: `kcloude-observability/cmd/server/main.go`
- Modify: `kcloude-observability/cmd/server/pipeline.go`（现有 alert-events 的 silence/ack/related-logs 与真实 Alertmanager 对接）

**Interfaces:**
- Consumes: Task 1 stack 状态、Task 3 monitoring CRD；`kcloude-system` `/internal/notify`；`kcloude-common/mq` producer；MySQL `observability_alert_events`。
- Produces:
  - `type alertmanagerAlert`、`alertmanagerAlertToEvent(alert, cluster) map[string]any`。
  - `alertmanagerRequest(ctx, clients, method, path string, body []byte) ([]byte, error)`：通过 `cattle-monitoring-system` 中 `rancher-monitoring-alertmanager:9093` 的 Kubernetes service proxy 调用 `/api/v2/alerts`、`/api/v2/silences`。
  - `silenceAlertEvent(ctx, conn, cacheClient, clients, event map[string]any, duration time.Duration, actor string) (map[string]any, error)`：在 Alertmanager 创建真实 silence（matchers 包含 alertname、cluster、可选 namespace），随后更新本地事件 `silencedUntil/silencedBy/alertmanagerSilenceID`。
  - `syncAlertmanagerEvents(ctx, conn, cacheClient, cluster string, alerts []alertmanagerAlert, notify func(event map[string]any, title string) error) (created, updated, resolved int, err error)`：upsert Firing/Silenced 事件，恢复缺失超过宽限期的本地事件并只通知一次恢复；保留 `ack/ackAt/related-logs`。
  - HTTP 路由：
    - `GET /api/observability/alertmanager/alerts?cluster=&namespace=`
    - `GET /api/observability/alertmanager/silences?cluster=`
    - `POST /api/observability/alertmanager/silences` body `{cluster,alertname,namespace?,pod?,instance?,duration?,comment?}` -> 创建真实 Alertmanager silence。
    - `DELETE /api/observability/alertmanager/silences/:id?cluster=` -> 删除真实 Alertmanager silence。
    - `POST /api/observability/alertmanager/sync?cluster=` -> 立即把 Alertmanager 告警同步到 Kcloude 事件表。
  - 后台轮询间隔 `ALERTMANAGER_POLL_INTERVAL`（默认 30s）读取 cluster 服务 `/api/cluster/clusters`，跳过未安装 monitoring 或不可达集群；每个集群使用服务身份，事件写入 source=`alertmanager`。

- [x] **Step 1: 写失败测试**
  - `TestAlertmanagerAlertToEventMapsLabelsStatusAndSilence` 用真实 Alertmanager v2 JSON 断言 `rule=alertname`、`target` 优先 pod/instance、`namespace`、`cluster`、`severity`、`source=alertmanager`、`silenced`、`fingerprint` 来自 API。
  - `TestSyncAlertmanagerEventsCreatesUpdatesResolvesAndNotifiesOnce` 用内存测试表/fake notify 验证首轮 Firing 写入并通知、重复轮不重复通知、改为 silenced 更新状态、缺失超过宽限期后 Resolved 且恢复通知只发一次。
  - `TestAlertmanagerSilenceRequestBuildsSafeMatchers` 断言只接受规定字段、duration 在 1m-7d、alertname 必填、namespace 启用时作为 matcher，非法值不写入集群。
  - `TestAlertmanagerServiceProxyRequests` 用 fake REST transport 断言 GET `/api/v2/alerts` 与 POST `/api/v2/silences` 请求路径、method、body 和 impersonation 配置正确，403/404 映射明确。
  - `TestAlertEventSilenceActionUsesAlertmanagerNotLocalOnly` 验证事件带 cluster 时调用真实 silence creator；无 cluster/全局兼容事件仍保留本地每事件 1 小时静默行为。
- [x] **Step 2: 运行 `go test ./cmd/server -run 'TestAlertmanager|TestSyncAlertmanager|TestAlertEventSilence' -count=1`，期望失败。**
- [x] **Step 3: 实现 Alertmanager proxy、事件同步、silence API 和轮询**
  - `alertmanagerRequest` 用 client-go service proxy 的 REST client（保留 impersonation）发送请求；所有外部 JSON 错误映射到明确错误，不从 URL 推断假成功。
  - `syncAlertmanagerEvents` 以 fingerprint+startsAt 生成稳定 ID `am-<fingerprint>-<unix>`；SQL 事务写入/更新，更新 `lastSeenAt`、`firing`、`silencedBy`、`inhibitedBy`、`receivers`、`labels/annotations`；超过 `2*ALERTMANAGER_POLL_INTERVAL+30s` 未出现即 Resolved 并发送一次恢复通知。
  - 通知调用 `notifyAlertChannels` 的同时传递事件 ID 和 alertmanager 元数据，保证仅在实际状态变化/恢复时调用；失败由 system 服务重试与审计。
  - 将现有 `alert-events` 的 `silence` 动作接到上述函数，`ack` 保持真实本地确认并记录 actor/time；`related-logs` 使用事件的 `cluster/namespace/pod` 过滤，不再只按 1000 条扫描。
  - 后台轮询使用 `SVC_CLUSTER` 内部调用列出集群；只对 `clients` 可访问且 monitoring CRD 存在的集群执行，首次失败写日志但不伪造事件。
- [x] **Step 4: 运行同一测试命令期望 PASS；运行 `go test ./... -count=1`。**
- [ ] **Step 5: 暂不提交。**

### Task 5: 通知渠道扩展、真实测试、重试、脱敏与审计

**Files:**
- Modify: `kcloude-system/cmd/server/notify.go`
- Modify: `kcloude-system/cmd/server/main.go`
- Create: `kcloude-system/cmd/server/notify_test.go`
- Modify: `kcloude-web/src/pages/Settings.jsx`

**Interfaces:**
- Consumes: `notifyChannels` 设置；`SMTP_*`、`SMS_WEBHOOK_URL`、`SMS_WEBHOOK_TOKEN` 环境；`netguard.SafeHTTPClient`；`kcloude-auth` `/internal/audit`。
- Produces:
  - `notifyDispatcher` 可注入 HTTP client 与 audit hook；`sendMessage` 支持 `邮件`、`Webhook`、`企业微信`/`WeCom`、`Slack`、`PagerDuty`、`短信`，未知类型返回 501/明确错误。
  - `postNotifyJSONWithRetry(ctx, target, payload, maxAttempts)`：429/5xx/网络错误最多 3 次，指数退避 200ms/400ms；4xx（除 408/429）不重试；返回 sanitized 错误，不包含 URL token。
  - `redactNotificationTarget(channelType, target string) string`：对 Webhook URL query/token、Slack/WeCom URL、PagerDuty routing key、SMS token 返回固定掩码，供日志、审计和错误使用；邮件只展示域名/地址掩码。
  - `auditNotificationSend(ctx, actor, action, channelType, name, cluster, result string)`：向 `SVC_SECURITY/internal/audit` 写真实审计记录，detail 只含脱敏目标、渠道类型、结果和重试次数。
  - `POST /api/system/notifications/test` 支持所有渠道；PagerDuty 使用 Events API v2 `routing_key`，Slack 使用 incoming webhook `text`，SMS 未配置 `SMS_WEBHOOK_URL` 返回 `501` 和明确依赖提示；成功/失败都写测试结果与审计。
- [x] **Step 1: 写失败测试**
  - `TestSendMessageSupportsExtendedChannels` 用 `httptest` + `ALLOW_PRIVATE_WEBHOOKS=1` 注入 dispatcher，断言 Slack JSON `{text}`、PagerDuty `{routing_key,event_action,payload}`、WeCom `{msgtype,text}`、Webhook `{event,title,message}` 真实发出；SMS 未配置返回 501 含依赖名。
  - `TestNotificationRetryRetriesFiveHundredAnd429ThenSucceeds` 让 mock 依次返回 500、429、204，断言请求 3 次且最终成功；`400` 只请求 1 次并失败。
  - `TestNotificationAuditAndErrorsRedactSecrets` 给 URL 加 `token=super-secret`、PagerDuty routing key、SMS token，断言错误 message、审计 detail、service debug log 中都不含明文 secret，只出现掩码。
  - `TestSendConfiguredNotificationsFiltersByChannelNameAndType` 断言过滤同时支持渠道名、中文类型和英文别名，停用渠道不发送。
- [x] **Step 2: 运行 `go test ./cmd/server -run 'TestSendMessage|TestNotification|TestSendConfigured' -count=1`，期望失败。**
- [x] **Step 3: 实现渠道、重试、脱敏与审计**
  - 把网络发送集中到一个可注入 `notifyHTTPClient` 的 helper；`sendMessage` 返回 `(status, message)`，所有错误经 `redactNotificationTarget` 处理。
  - 在测试/内部通知 handler 中从签名头构造 `middleware.WithIdentityGroups`，把 actor 传给审计；`notifyInternalHandler` 接受可选 `cluster/eventId/actor` 元数据，但只用于审计和展示，不执行任意命令。
  - 保存 `notifyChannels` 时保留既有未提交的 `test` 字段；失败测试不写入成功状态，只写 `test:失败` 与脱敏原因。
  - 更新 Settings 页面渠道类型为 `邮件/Webhook/企业微信/WeCom/Slack/PagerDuty/短信`，按类型显示目标和依赖提示；不在控制台或错误提示中打印完整目标。
- [x] **Step 4: 运行同一测试命令期望 PASS；运行 `go test ./... -count=1`。**
- [ ] **Step 5: 暂不提交。**

### Task 6: Logging Operator CRD、Fluentd/Fluent Bit 采集与日志检索时间范围/回退

**Files:**
- Create: `kcloude-observability/cmd/server/logging_resources.go`
- Create: `kcloude-observability/cmd/server/logging_resources_test.go`
- Modify: `kcloude-observability/cmd/server/main.go`
- Modify: `kcloude-observability/cmd/server/pipeline.go`
- Modify: `kcloude-common/crud/crud.go`（仅给 `ListQuery` 增加通用时间范围字段并在 SQL 列表应用）
- Modify: `kcloude-common/search/search.go`（仅给日志检索增加时间范围与 namespace 精确过滤）

**Interfaces:**
- Consumes: Task 1 logging stack 与默认 Kafka pipeline；现有 `storeLogEntry`/`consumeLogMessage`/`obsES`/`obsProducer`；`k8s.RegisterLiveResource`。
- Produces:
  - GVR `logging.banzaicloud.io/v1beta1` 的 `flows`、`outputs`、`clusterflows`、`clusteroutputs`、`loggings`。
  - 路由 `/api/observability/log-flows`、`log-outputs`、`cluster-log-flows`、`cluster-log-outputs`，以及只读 `/api/observability/logging-instances`；真实 CRD list/get/create/update/delete 使用 impersonation，Flow/Output namespaced 受 Project 范围约束，ClusterFlow/ClusterOutput 仅集群管理员或显式授予的 cluster 角色可用。
  - `validateLoggingResource(object *unstructured.Unstructured) error`：Flow 必须可匹配 selector 或 outputRefs、Output 必须恰好配置一种有效输出类型（kafka/elasticsearch/http/fluentd 等）、Cluster 级资源名称不得与 Kcloude 默认 `kcloude-*` 冲突（除管理员更新自身托管对象）。
  - `normalizeLogEntry(entry map[string]any) map[string]any`：兼容 `{pod,msg,level,cluster,namespace}`、Fluentd/Kafka JSON（`kubernetes.namespace_name/pod_name/container_name`、`message`/`log`、`@timestamp`、`stream`），输出统一字段、RFC3339/常见时间格式归一为 `YYYY-MM-DD HH:mm:ss`、生成稳定幂等 `id`。
  - `logsResource(es *search.Client) *crud.Resource`：保留 ES 优先、错误时返回 `handled=false` 让 `crud` 回退 MySQL；`Filter` 增加 `namespace`、`cluster`，`TimeField="time"`，支持 `start/end` 时间范围。
- [x] **Step 1: 写失败测试**
  - `TestNormalizeLogEntryFromFluentdKafkaPayload` 断言嵌套 `kubernetes` 字段、`message`、`@timestamp`、cluster/namespace/pod/container/stream/level 正确归一化；同一输入生成稳定 ID，不同消息生成不同 ID。
  - `TestValidateLoggingCRDs` 覆盖空输出类型、多个输出类型、空 Flow match/outputRefs、非法 cluster 级资源名称。
  - `TestLogsListTimeRangeAppliedToMySQLAndESSearch` 用 fake ES/内存数据和 `ListQuery{Start,End}` 断言范围过滤；ES 返回错误时 `ExternalList` 返回 `handled=false`，MySQL 行仍可读取。
  - `TestStoreLogEntryPersistsToMySQLEvenWhenESReturnsError` 用不可达 ES 客户端验证写入 MySQL 成功且 ES 错误不阻止消费位点；重复 ID 幂等。
- [x] **Step 2: 运行 `go test ./cmd/server -run 'TestNormalizeLogEntry|TestValidateLogging|TestLogsListTimeRange|TestStoreLogEntry' -count=1` 与 `kcloude-common` 相关测试，期望失败。**
- [x] **Step 3: 注册日志 CRD、实现归一化与时间过滤**
  - 注册 `log-flows`/`log-outputs`（namespaced）和 `cluster-log-flows`/`cluster-log-outputs`（cluster-scoped）真实 CRD 路由；对 Output 的敏感 `spec.*.password/token/secret` 在响应中脱敏，不返回明文。
  - `storeLogEntry` 先调用 `normalizeLogEntry`；MySQL 写入失败返回错误，ES 异步写失败只记日志；`consumeLogMessage` 对 malformed/重复日志幂等跳过。
  - 给 `crud.ListQuery` 增加 `Start/End`，对 `Resource.TimeField` 在 SQL WHERE 中生成 `>=`/`<=` 条件；`search.Client` 新增/扩展日志检索支持 `range` 查询与 `namespace` 精确过滤，旧签名调用保持兼容。
  - 日志 resource 增加 `namespace` 过滤和 `TimeField`；`ExternalList` 从 `q.Filters` 提取 `cluster/namespace/level/pod` 和 `q.Start/q.End`，ES 失败返回 `false`，由通用 `crud` 继续查 MySQL。
  - 将 Task 1 的默认 ClusterFlow/Output 配置与 CRD 路由解耦：CRD 可手工 CRUD；默认 Flow 只在配置了 Kafka brokers 时创建，日志消费仍走已有 Kafka/HTTP/ES 双写。
- [x] **Step 4: 运行同一测试命令期望 PASS；运行 `go test ./... -count=1`。**
- [ ] **Step 5: 暂不提交。**

### Task 7: Kubernetes Events 中心、资源关联与 Project/RBAC 范围

**Files:**
- Create: `kcloude-observability/cmd/server/events_center.go`
- Create: `kcloude-observability/cmd/server/events_center_test.go`
- Modify: `kcloude-observability/cmd/server/main.go`

**Interfaces:**
- Consumes: `corev1.Events`、`kcloude-common/middleware.NamespaceScopeFromRequest`、`ClientsForClusterFromContext`、MySQL `observability_alert_events/observability_logs`。
- Produces:
  - `eventRowFromKube(event corev1.Event, cluster string) map[string]any`，字段 `id/type/reason/message/cluster/namespace/resourceKind/resourceName/resourceUid/object/count/firstTime/lastTime/source/relatedAlerts/relatedLogs`。
  - `listKubernetesEvents(ctx, conn, clients, cluster, filters, allowedNamespaces, restricted, page, pageSize) ([]map[string]any, int64, error)`：支持 `namespace/resourceKind/resourceName/keyword/type/start/end` 过滤、时间倒序、分页、最大 200 条；受限用户不得请求/返回范围外 namespace。
  - `attachEventAssociations(ctx, conn, cluster, rows)`：按事件关联对象和时间窗口查询最近告警（最多 5 条）与日志计数/最近 3 条，只读真实 MySQL/ES 结果；无关联时返回空。
  - `GET /api/observability/events?cluster=&namespace=&kind=&name=&keyword=&type=&start=&end=&page=&pageSize=`。
- [x] **Step 1: 写失败测试**
  - `TestEventRowFromKubePreservesRealFieldsAndTimes` 断言 `InvolvedObject`、count、first/last timestamp、reason/type/message 和时间格式来自 Event，不缺字段时不用空字符串伪造。
  - `TestListKubernetesEventsFiltersAndSortsByLastTime` 用 fake client 验证 resourceKind/resourceName/keyword/type/time 过滤、倒序分页和 total；受限命名空间只返回允许的 namespace。
  - `TestAttachEventAssociationsLinksAlertsAndLogsWithinWindow` 用临时测试库或 mock query 验证 Pod 事件关联同 namespace 的 Firing 告警和日志，其他 namespace 的日志/告警不被关联。
  - `TestEventsCenterRejectsOutOfScopeNamespace` 断言 Project 用户请求未绑定 namespace 返回 403，未传 namespace 时只查询允许 namespace。
- [x] **Step 2: 运行 `go test ./cmd/server -run 'TestEventRow|TestListKubernetesEvents|TestAttachEventAssociations|TestEventsCenter' -count=1`，期望失败。**
- [x] **Step 3: 实现 Events 查询、分页、关联与权限**
  - 使用 `clients.Kube.CoreV1().Events(namespace).List`，受限用户按 `allowedNamespaces` 逐命名空间 list（空集合直接返回空）；管理员/集群成员可全集群 list 后按筛选过滤。
  - 关联查询设置合理上限，错误只记录 warning 并保持事件列表可用，不把关联失败变成事件伪造；所有时间比较按规范化的 `YYYY-MM-DD HH:mm:ss`。
  - 路由写入 `observability` resource `events`；`kcloude-auth` 的 `events` 保持 `ScopeProject`，使 Project 受限用户只看到绑定命名空间；集群级角色可看全集群。
- [x] **Step 4: 运行同一测试命令期望 PASS；运行 `go test ./... -count=1`。**
- [ ] **Step 5: 暂不提交。**

### Task 8: RBAC/Project 权限映射、下游 Kubernetes 聚合角色与告警规则范围

**Files:**
- Modify: `kcloude-auth/internal/rbac/permission.go`
- Modify: `kcloude-auth/internal/rbac/builtin.go`
- Modify: `kcloude-auth/internal/rbac/rbac_test.go`
- Modify: `kcloude-auth/cmd/server/downstream_rbac.go`（仅必要聚合角色准备）
- Modify: `kcloude-gateway/cmd/server/authorize.go`、`authorize_test.go`
- Modify: `kcloude-auth/cmd/server/main.go`（仅内部权限同步挂钩，如需要）

**Interfaces:**
- Consumes: Task 1 的 `kcloude-monitoring-ui-access` ClusterRole；现有 `PermissionForRequest`、`resourceScope`、`Authorize`、`ensureRoleBinding`。
- Produces:
  - `PermissionForRequest` 新映射：
    - `stacks` -> `monitoringstacks`，ScopeCluster；
    - `monitoring/query|query_range|overview` -> `monitoringqueries`，ScopeProject；
    - `prometheus-rules` -> `prometheusrules`，ScopeProject；
    - `service-monitors` -> `servicemonitors`，`pod-monitors` -> `podmonitors`，`alertmanager-configs` -> `alertmanagerconfigs`，ScopeProject；
    - `alertmanager` alerts -> `alerts`，silences -> `alertmanagersilences`，ScopeProject；
    - `log-flows`/`log-outputs` -> `loggingflows`/`loggingoutputs`，ScopeProject；
    - `cluster-log-flows`/`cluster-log-outputs` -> `clusterloggingflows`/`clusterloggingoutputs`，ScopeCluster；
    - `events` -> `events`，ScopeProject。
  - `projectResources`/`project-member`/`read-only` 增加 `monitoringqueries`、`prometheusrules`、`servicemonitors`、`podmonitors`、`alertmanagerconfigs`、`alertmanagersilences`、`loggingflows`、`loggingoutputs`、`events`；写权限仅 project-member/project-owner，read-only 只读；cluster 级 `monitoringstacks`、`clusterloggingflows`、`clusterloggingoutputs` 仅 cluster-admin/cluster-owner/admin。
  - Gateway `isClusterScopedPath` 将所有 `/api/observability/*` 视为需要 `cluster` 参数的路径（日志列表也要求 cluster，外部接入模式除外由后端明确报错），并传递 `namespace`（query/body）与 `cluster` 给 RBAC。
- [x] **Step 1: 写失败测试**
  - `TestObservabilityPermissionMapping` 覆盖 monitoring install/query/range/overview、PrometheusRule/ServiceMonitor/PodMonitor/AlertmanagerConfig、Alertmanager silence、Logging Flow/Output/ClusterFlow/ClusterOutput、Events 的 resource/verb/scope 期望。
  - `TestProjectObservabilityRoleScopes` 断言 project-member 可写 Project 内日志/告警 CRD 且有 query/events 读权限，read-only 只能读，cluster-level stack/ClusterFlow/ClusterOutput 被普通 project-member 拒绝。
  - `TestGatewayObservabilityRequiresClusterAndPassesNamespace` 断言无 cluster 的 observability 请求被拒绝，project 用户携带绑定 namespace 能通过，越权 namespace 被 Auth 拒绝。
- [x] **Step 2: 运行 `go test ./internal/rbac ./cmd/server -run 'TestObservability' -count=1`、`go test ./cmd/server -run 'TestGatewayObservability' -count=1`，期望失败。**
- [x] **Step 3: 实现映射、角色规则和范围传递**
  - 保持现有 cluster/project/fleet 授权分支不变，只在 observability 精确路径前缀增加映射；日志/告警/事件资源已在 `resourceNamespaced` 或新增 Filter/TimeField 后受通用 namespace 过滤。
  - 在 monitoring 安装任务成功后维护 `kcloude-monitoring-ui-access` 聚合角色；logging chart 自带 `logging-view`/`logging-operator-edit` 的 aggregation 标签已覆盖项目 edit/view 绑定，不额外复制 chart 规则。
  - Project 用户对 `alert-rules`/`prometheus-rules`/`log-flows` 等写请求必须携带绑定 namespace；`crud` 与 live resource handler 双重校验，不能仅靠前端。
- [x] **Step 4: 运行同一测试命令期望 PASS；运行 auth/gateway 全量测试。**
- [ ] **Step 5: 暂不提交。**

### Task 9: Kcloude 风格前端页面与 API 封装

**Files:**
- Create: `kcloude-web/src/api/observability.js`
- Modify: `kcloude-web/src/pages/observability.jsx`
- Modify: `kcloude-web/src/pages/Settings.jsx`
- Modify: `kcloude-web/src/App.jsx`、`kcloude-web/src/menu.jsx`
- Create/Modify: `kcloude-web/src/api/client.js`（仅必要导出 helper）

**Interfaces:**
- Consumes: Task 2/3/4/6/7 的 HTTP API；`postJson`、`updateLiveResource`、`removeLiveResource`、`listResource`、`request`。
- Produces:
  - `kcloude-web/src/api/observability.js`：
    - `fetchObservabilityStacks(cluster)`、`installObservabilityStack(cluster, component, version)`、`uninstallObservabilityStack(cluster, component)`；
    - `fetchMonitoringOverview(cluster, range)`、`queryPrometheus(cluster, query, time)`、`queryPrometheusRange(cluster, query, start, end, step)`；
    - `fetchAlertmanagerAlerts(cluster, namespace)`、`fetchAlertmanagerSilences(cluster)`、`createAlertmanagerSilence(payload)`、`deleteAlertmanagerSilence(cluster, id)`、`syncAlertmanager(cluster)`。
  - Monitoring 页面保持 Kcloude 卡片/环形图/表格风格：组件状态卡（monitoring/logging 安装/升级/卸载）、Prometheus 真实 KPI 与趋势线、节点/namespace/workload 资源表；无数据/未安装时显示状态与操作按钮，不生成假 0 数据。
  - AlertRules 页面保留 Kcloude 自定义规则 CRUD，新增 namespace 字段、Prometheus 同步按钮/状态列；新增 `Alertmanager` 页面展示真实 Alerts/Silences，支持创建/删除 silence 和 AlertmanagerConfig JSON 弹窗。
  - Logging 页面展示 logging stack 状态、默认 Kafka 采集状态，提供 Flow/Output/ClusterFlow/ClusterOutput 的 JSON CRUD 面板和真实 status/conditions。
  - Events 页面展示 Kubernetes Events 列表、类型/原因/资源/集群/命名空间/时间筛选、分页与关联告警/日志摘要。
  - Logs 页面新增集群、namespace、等级、Pod、关键字过滤，时间范围（1h/6h/24h/自定义）与排序选择；ES 查询失败后的结果仍显示并标注回退状态。
  - Settings 通知渠道选择器新增 Slack/PagerDuty/WeCom/短信及目标提示，保留 Email/Webhook/企业微信。
- [x] **Step 1: 先运行 `npm run build` 记录基线通过。**
- [x] **Step 2: 实现 API 封装和页面，所有按钮只调用真实 API，错误原样展示；不引入 Rancher UI 组件或路由。**
- [x] **Step 3: 运行 `npm run build`，期望 PASS；检查新增页面无 Rancher 品牌/复制布局，菜单层级与现有 Kcloude 风格一致。**
- [ ] **Step 4: 暂不提交。**

### Task 10: 文档、Schema/环境变量与 OrbStack 真实验收清理

**Files:**
- Modify: `docs/RANCHER_BUSINESS_ALIGNMENT_PLAN.md`
- Modify: `docs/RANCHER_FEATURE_GAP_ANALYSIS.md`
- Modify: `backend/.env.example`、`backend/README.md`、`scripts/README.md`（仅新增 P5 配置说明）
- Modify: `backend/deploy/mysql/init/01_schema.sql`（仅在新增表/字段时由生成器同步；P5 优先不新增表）
- Modify: `kcloude-observability/Dockerfile`（仅在需要镜像依赖时调整）

**Interfaces:**
- Consumes: Tasks 1-9 的全部接口、前端页面和真实集群行为。
- Produces: 可复现的环境变量示例（`PROMETHEUS_URL`、`OBSERVABILITY_CHART_BASE_URL`、`LOGGING_KAFKA_BROKERS`、`KCLOUDE_LOG_TOPIC`、`ES_URL`、`ALERTMANAGER_POLL_INTERVAL`、`SMS_WEBHOOK_URL`）和实际验收记录；文档明确“兼容外部 Prometheus/ES 接入”和“Kcloude 自有告警规则与 Rancher PrometheusRule 两种模式”的边界。
- [ ] **Step 1: 运行 `node backend/deploy/scripts/gen-seed.mjs`，确认没有意外的表结构漂移并检查 `git diff --check`。**
- [ ] **Step 2: 启动临时 MySQL 库、auth/cluster/observability/system/gateway 服务和临时 Kafka/ES（或真实可用目标），导入 OrbStack 集群。**
- [ ] **Step 3: 通过 API 安装 Rancher v2.11 monitoring 与 logging chart；等待真实 CRD、Prometheus、Grafana、Alertmanager、Logging Operator、Fluent Bit、Fluentd Ready。**
- [ ] **Step 4: 用 Prometheus API/overview 查询节点/namespace/workload 指标；创建真实 ServiceMonitor/PodMonitor/PrometheusRule/AlertmanagerConfig，修改测试 exporter 使规则触发，验证 Prometheus 评估 -> Alertmanager 告警 -> Kcloude AlertEvents -> 通知 -> silence -> 恢复全链路；同时验证 External `PROMETHEUS_URL` 模式。**
- [ ] **Step 5: 配置邮件/Webhook/企业微信/WeCom/Slack/PagerDuty 的可达测试目标并调用真实测试接口；SMS 未配置时核对 501 与依赖提示；检查审计/错误中没有密钥明文。**
- [ ] **Step 6: 用 Logging Operator 的 Flow/Output 真实采集测试 Pod 日志到 Kafka（Kcloude consumer 写入 MySQL+ES），验证按 cluster/namespace/Pod/关键字/时间范围检索；停止 ES 后重试查询确认 MySQL 回退，再恢复 ES。**
- [ ] **Step 7: 创建真实 Pod/Deployment Event，验证 Events 中心过滤、分页、Project namespace 范围，以及告警/日志/工作负载关联。**
- [ ] **Step 8: 运行 `bash scripts/test-all.sh`、`bash scripts/build-all.sh`、`npm run build`、`git diff --check`、`node --check backend/deploy/scripts/gen-seed.mjs`。**
- [ ] **Step 9: 卸载 monitoring/logging chart、删除测试 CRD/Namespace/Pod/ServiceMonitor/AlertmanagerConfig/Silence/Flow/Output、停止并删除临时 Kafka/ES/服务、移除临时 MySQL 库与测试用户，确认集群恢复到测试前状态、相关端口无残留。**
- [ ] **Step 10: 更新两份文档，记录真实测试结果、未覆盖边界和 P5 验收结论。**

## Verification Boundaries

- P5 E2E 必须在 OrbStack 真实 Kubernetes 上运行，不能用 fake client 或 MySQL 状态替代 chart/Prometheus/Alertmanager/Logging Operator 的验证。
- 测试 Kafka/ES 如使用临时容器或集群内临时实例，必须在 Task 10 清理；不能依赖修改宿主长期容器的配置作为产品能力。
- OrbStack 单节点下可精简 monitoring 非必需子组件（Thanos/Prometheus Adapter/Windows exporter/非 Kubernetes 控制面 exporters），但 Prometheus、Grafana、Alertmanager、node exporter、kube-state-metrics、Prometheus Operator 和所需 CRD 必须真实运行。
- 外部 `PROMETHEUS_URL` 与 ES 模式只作为兼容接入/回退，不能因未配置集群内组件就把真实组件状态标成成功。
