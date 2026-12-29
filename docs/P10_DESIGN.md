# P10 统一集群工具安装器与专属资源页面编码级设计

对应计划：`docs/superpowers/plans/2026-12-27-remaining-execution-plan.md` §8（O01–O06、F06）。按 Q8：统一安装器放 `kcloude-workload`，作为 `cluster-tools` 资源；P5 Monitoring / Logging / alerting-drivers 的安装入口迁入统一安装器，旧 `/api/observability/stacks*` 路由委托到统一实现；Istio 与 Gatekeeper 提供专属资源页面；NeuVector / Longhorn 提供状态与 Launch。默认 chart 仓库沿用 Rancher v2.11 `https://charts.rancher.io/assets`，支持环境变量覆盖离线源。

## 1. 服务与数据

- 服务：`kcloude-workload`（端口 9002，模块 `workload`）。
- 工具目录（7 个）：`monitoring`、`logging`、`alerting-drivers`、`istio`、`gatekeeper`、`neuvector`、`longhorn`。
  - 固定 Rancher v2.11 对齐版本：Monitoring `106.0.0+up66.7.1-rancher.2`（CRD `rancher-monitoring-crd`）、Logging `106.0.0+up4.10.0-rancher.1`（CRD `rancher-logging-crd`）、alerting-drivers `106.0.0`、Istio `106.0.0+up1.22.1`、Gatekeeper `104.0.1+up3.13.0`（Catalog 无 106.0.0，取 release-v2.11 Catalog 最新）、NeuVector `106.0.0+up2.8.5`、Longhorn `106.0.0+up1.6.4`（CRD `longhorn-crd`）。
- 操作记录复用 `workload_helm_operations`：`action` 为 `cluster-tool-install|upgrade|configure|uninstall|remove-crds`，`payload` 保存 `tool/cluster/version/values`；后台队列 worker 分派到 `executeClusterToolOperation`，不触发 helm-app 刷新；审计 resource 为 `cluster-tools`，action 保持原值。
- 不新增数据表；迁移脚本 `backend/deploy/mysql/migrations/20261231_p10.sql` 仅将 `system_features.istio-virtual-service-ui` 的 `value/default` 置为 `true`（与 Rancher v2.11 默认值一致），新库由 `kcloude-system` 启动 seed 默认 true。

## 2. 接口面

| 接口 | 权限 | 说明 |
| --- | --- | --- |
| `GET /api/workload/cluster-tools?cluster=` | `cluster-tools get`（ScopeCluster） | 返回 7 个工具的安装状态、release/CRD 状态、就绪/工作负载、values/schema、最新操作 job 与错误 |
| `GET /api/workload/cluster-tools/:id/values-schema` | 同上 | 返回工具 values JSON Schema 与默认值 |
| `POST /api/workload/cluster-tools/install`、`/upgrade`、`/uninstall`、`/remove-crds` | install/upgrade→update；uninstall/remove-crds→delete（ScopeCluster） | 请求 `{cluster, tool, version?, values?}`；校验工具/版本/values、安装状态与并发任务（409），落库操作后立即返回 Pending；`remove-crds` 要求主组件已卸载且仅适用于有独立 CRD chart 的工具 |
| `POST /api/workload/cluster-tools/:id/configure` | update | 等价升级/配置已有 release，请求 `{cluster, values}` |
| `POST /api/workload/cluster-tools/:id/launch` | update | 对已就绪的 NeuVector/Longhorn（及支持 UI 的工具）签发 60 秒一次性 ticket，返回 `{path, ticket, expiresIn}` |
| `ANY /v1/tool-proxy/:cluster/:tool[/path]` | 签名 cookie 会话 | 用 ticket 换取 HttpOnly 签名 cookie，经 Kubernetes Service proxy 转发到工具 UI；重写 `Location`，非管理员请求下游 impersonation |
| `GET/POST/PUT/DELETE /api/observability/stacks*` | 原权限不变 | 兼容委托到 `cluster-tools`，旧响应结构保持为 map |

## 3. Helm 与工具语义

- Chart 下载：`CLUSTER_TOOL_CHART_BASE_URL`（回退 `OBSERVABILITY_CHART_BASE_URL`，默认 `https://charts.rancher.io/assets`）拼接 `<chart>-<version>.tgz`；URL 经 netguard 校验，限制 32MB，支持离线镜像源。
- 安装/升级：下载 chart 后创建/标记系统命名空间（`field.cattle.io/projectId=system`），使用 Helm SDK install/upgrade（wait=true，超时 10 分钟，MaxHistory 5，升级 ResetValues）；有独立 CRD chart 的工具先确保 CRD chart 已安装（Monitoring/Logging/Gatekeeper/Longhorn）。
- Values：各工具内置小型化默认 values（资源 requests/limits、关闭不需要的组件）；用户覆盖值经工具白名单校验；`global.kubectl` 可用 `OBSERVABILITY_KUBECTL_REPOSITORY/TAG` 覆盖，避免新 Kubernetes 上 kuberlr 镜像找不到 kubectl 导致 `patch-sa` hook 卡住。
- 后置配置：Monitoring 创建 `kcloude-monitoring-ui-access` ClusterRole；Logging 在 `LOGGING_KAFKA_BROKERS` 配置时创建到 Kafka 的 ClusterFlow/ClusterOutput 流水线；Istio 不强制 Kiali；Gatekeeper 使用 Catalog 版本。
- 卸载：仅卸载主 release，保留命名空间、CRD chart 与用户自定义资源；对 operator finalizer 做收尾处理；`remove-crds` 显式删除对应 CRD chart 的 CRD 及其下自定义资源。
- Launch 代理：ticket 60 秒一次性、内存消费；cookie 使用 JWT secret HMAC 签名并绑定 cluster/tool/actor/groups/expires；代理目标为对应工具 Service；管理员使用服务身份，非管理员透传下游 impersonation 头；响应 `Location` 重写回 `/v1/tool-proxy/...`。

## 4. 专属资源页面与 Feature

- Istio（`kcloude-network`）：新增 live resource `istio-virtual-services`、`istio-destination-rules`（`networking.istio.io/v1beta1`），提供列表/创建/读取/更新/删除；中间件校验 Feature `istio-virtual-service-ui`，关闭时返回 412。
- Gatekeeper（`kcloude-config`）：新增 live resource `gatekeeper-templates`（`templates.gatekeeper.sh/v1beta1` constrainttemplates）；新增 `/api/config/gatekeeper-constraints` 列表/创建与 `/:kind/:name` 读取/更新/删除，动态 discovery `constraints.gatekeeper.sh/v1beta1`；CRD 未安装时返回 412/提示。
- 前端：新增集群工具页面（`/workloads/cluster-tools`）、Istio VirtualService/DestinationRule 页面（`/network/istio-virtual-services`、`/network/istio-destination-rules`）与 Gatekeeper ConstraintTemplate/Constraint 页面（`/config/gatekeeper-templates`、`/config/gatekeeper-constraints`）；Monitoring/Logging 页面 API 切换到 `cluster-tools`，旧 `observability` API 保留兼容。

## 5. 验收边界

- 单测：工具目录/版本/chart URL、values 默认与覆盖、路径与票据会话、Istio live resource 与 Feature 412、Gatekeeper 模板/约束解析、RBAC 权限映射。
- 本地运行时：在真实 Kubernetes 上逐个安装/升级/配置/卸载/删除 CRD/读状态；装不上的记录真实原因，不伪造成功；卸载不丢用户资源；Launch 代理通过 Kubernetes Service proxy 实际访问 UI。
- 真实浏览器交互、air-gap 离线源与多实例操作队列协调记录在 `docs/PENDING_ACCEPTANCE.md`。
