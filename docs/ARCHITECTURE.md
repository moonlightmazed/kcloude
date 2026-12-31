# KubeMan / Kcloude 架构说明

Kubernetes 管理平台后端：Go + Hertz（HTTP）+ Kitex（RPC）+ MySQL，按需接入 Redis / Kafka / Elasticsearch。
前端位于 `apps/web/`，后端服务位于 `services/`，共享库位于 `packages/`，部署与 SQL 位于 `deploy/`。

分析过程与选型依据见 [`docs/ANALYSIS_PROMPT.md`](../docs/ANALYSIS_PROMPT.md)。

## 架构

```
浏览器
  │  /api/*（Vite 代理到 127.0.0.1:8080）
  ▼
gateway（Hertz，8080） ── Kitex RPC ──▶ security（Kitex，8881）
  │ 校验令牌后转发                         Login / VerifyToken / WriteAudit
  ├─▶ cluster        9001   clusters, nodes, ops
  ├─▶ workload       9002   deployments, pods, statefulsets, daemonsets, jobs, cronjobs, helm-apps
  ├─▶ network        9003   services, ingresses, policies
  ├─▶ storage        9004   volumes, classes, snapshots
  ├─▶ config         9005   configmaps, secrets, hpas
  ├─▶ security       9006   users, roles, tenants, audit-logs, project-namespaces（同时提供 Kitex RPC）
  ├─▶ observability  9007   monitoring stacks（Monitoring / Logging / Alerting Drivers）、监控资源、alert-events、logs、事件中心
  ├─▶ ops            9008   backups, resource-sets, platform-backups, platform-restores, scan-profiles, cluster-scans, scan-reports, scan-benchmarks
  ├─▶ delivery       9009   releases
  ├─▶ operation      9010   cost-rows, invoices, tickets
  ├─▶ system         9011   settings
  ├─▶ fleet          9012   fleet-settings, Fleet CRD 资源与 Workspace RBAC
  └─▶ provisioning   9013   集群供给：云凭据、节点驱动、KDM、机器配置、供给集群/机器/Plan、模板、托管集群与 Kontainer 驱动
```

- 每个模块一个目录、一个可执行进程、一个 HTTP 端口；模块之间不直接访问对方的数据表。
- 公共能力在 `packages/common/`：MySQL 连接、通用 CRUD、Redis 缓存、Kafka 生产者、ES 日志检索、JWT、统一响应、Kitex 客户端。
- Kitex IDL 在 `packages/api/idl/`，生成代码在 `packages/api/kitex_gen/`（命令：`kitex -module kcloudde packages/api/idl/security.thrift`）。
- 数据表采用「固定列 + JSON 摘要」：`id`、`name`（用于关键字）、`data JSON`（Kubernetes 对象摘要）。关键字、筛选、排序都走白名单字段，SQL 全部参数化。

## 集群导入与 Agent（P2）

导入已有集群默认走 Agent 流程：

1. 管理员调用 `POST /api/cluster/import`，平台创建 `Pending` 集群、生成一次性注册 Token（仅返回一次、数据库只存 SHA-256 哈希）和 manifest。
2. manifest 在目标集群创建 `kcloude-system` Namespace、ServiceAccount、高权限 ClusterRoleBinding、身份 Secret 和单副本 `kcloude-agent` Deployment。
3. Agent 在集群内用一次性 Token 调用 `/v1/agent/register`，换取 `ka_` 长期凭据并写回身份 Secret（删除一次性 Token）；随后通过出站 WebSocket + yamux 隧道连接 `/v1/agent/connect`。
4. 平台通过统一内部 Kubernetes 代理访问集群，按用户/组执行 impersonation；用户 kubeconfig 的 server 指向 `${PUBLIC_URL}/k8s/clusters/{clusterId}`，Token 绑定真实用户与单个集群，可即时吊销。

生产配置要求：

- `PUBLIC_URL` 必须是 `https://` 公网地址。
- Agent 回连地址必须使用 `wss://`；可用 `KCLOUDE_AGENT_SERVER_URL` 单独覆盖，manifest 生成时会强制校验。
- `KCLOUDE_AGENT_IMAGE` 指向可被目标集群拉取的 Agent 镜像。
- 私有 CA 的 HTTPS 代理可配置 `KCLOUDE_KUBECONFIG_CA_FILE`，生成用户 kubeconfig 时写入 `certificate-authority-data`。
- 本地 OrbStack 容器访问宿主机网关可用 `KCLOUDE_AGENT_SERVER_URL=ws://host.docker.internal:8080` 并把 `GATEWAY_LISTEN` 设为 `0.0.0.0:8080`；用户 kubectl 需要 HTTPS 终止代理并使用 CA。

本地构建 Agent 镜像：

```bash
docker build -f services/agent/Dockerfile -t kcloude-agent:dev .
```

注册 Token 与 kubeconfig Token 明文不会写入日志或列表；重置注册会立即使旧 Agent 凭据失效并断开当前隧道。

## 中间件使用决策

| 中间件 | 是否必需 | 用在哪 | 不可用时 |
| --- | --- | --- | --- |
| MySQL | 是 | 所有模块的数据存储 | 服务启动失败 |
| Redis | 否 | 通用列表查询缓存（15 秒 TTL + 版本号失效），写操作自增版本号 | 自动降级为直连 MySQL |
| Kafka | 否 | 安全服务发布 `kcloudde.audit` 审计事件；可观测性服务消费 `kcloudde.logs` 日志事件落库（Logging 组件 → Kafka → 日志中心） | 跳过发送 / 消费，核心流程仍可用 |
| Elasticsearch | 否 | 日志检索 `kcloudde-logs` 与审计日志检索 `kcloudde-audit`（`ES_URL` 配置后优先走 ES） | 回退 MySQL 查询。`kubernetes` / `kubernetes_namespace` 字段按 `flattened` 映射，启动时会向已有索引追加该映射，追加失败会在启动日志中报 `es update mapping` 错误；老索引需要删除后重建 |
| 登录限流 | 否 | 网关按 IP + 用户名统计失败次数（默认 1 分钟 10 次，拒绝返回 429） | 仅内存计数，多实例部署需改共享存储 |

## 目录结构

```text
.
├── apps/
│   └── web/                         React + Vite 前端控制台
├── services/                        可独立部署的后端服务（每服务一个 Go module）
│   ├── gateway/                     Hertz 网关（登录、鉴权、授权、转发、总览、审计）
│   ├── auth/                       安全服务（用户/角色/租户/审计/检查 + Kitex RPC）
│   ├── cluster/                     集群、节点、运维任务、Agent 隧道与 kubeconfig
│   ├── workload/                    工作负载、Helm、Catalog、集群工具与终端
│   ├── network/                     网络资源、Ingress、Istio VirtualService/DestinationRule
│   ├── storage/                     存储卷、StorageClass、快照与 PV
│   ├── config/                      ConfigMap、Secret、HPA、Gatekeeper
│   ├── observability/               监控、日志、告警、事件中心与旧 stacks 委托
│   ├── ops/                         备份恢复、CIS 扫描、巡检
│   ├── delivery/                    发布与 GitOps 交付
│   ├── operation/                   成本计量、账单、工单
│   ├── system/                      系统设置、Feature Flag、Token、通知
│   ├── fleet/                       Rancher Fleet 管理、GitRepo/Bundle/Workspace RBAC
│   ├── provisioning/                RKE2/K3s 供给、机器/Plan/模板/快照与托管集群
│   └── agent/                       集群内 Agent（节点引导与资源同步）
├── packages/
│   ├── common/                      公共库（config/db/cache/mq/search/auth/crud/middleware/k8s）
│   └── api/                         Thrift IDL 与 Kitex 生成代码
├── deploy/
│   ├── docker-compose.yml           本地 MySQL / Redis / Kafka / Elasticsearch
│   ├── mysql/init/                  自动生成的建表与最小初始化 SQL
│   ├── mysql/migrations/            阶段数据库迁移脚本
│   ├── scripts/                     种子生成、密码哈希、ES 日志导入脚本
│   └── Dockerfile.template          服务镜像 Dockerfile 模板
├── scripts/                         本地构建、测试、启动脚本
├── docs/                            架构、设计、验收与实施记录
├── go.work                          多模块 Go 工作区
├── Makefile
└── .env.example
```

## 快速开始

前置：Go 1.26+（各模块 `go.mod` 均为 `go 1.26.0`）、Node 20+、Docker。

```bash
# 1. 启动基础设施（Compose 使用 13306 / 16379 / 19092 / 19200 端口，避免和本机已有服务冲突）
docker compose -f deploy/docker-compose.yml up -d

# 2. 启动全部后端服务与前端（首次会编译；日志写入 /tmp/kcloude-logs/<service>.log）
make dev
# 等价于：REDIS_ADDR=127.0.0.1:16379 bash scripts/start-all.sh
```

验证：

```bash
# 首次启动会在 auth 日志中输出 admin 的一次性随机初始密码；
# 也可在首次启动前设置 ADMIN_PASSWORD 指定初始密码。
curl -s -X POST http://127.0.0.1:8080/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<首次启动日志中的管理员密码>"}'

TOKEN=<上一步返回的 token>

# 列表：分页 + 排序 + 关键字 + 筛选
curl -s "http://127.0.0.1:8080/api/workload/pods?page=1&pageSize=8&sortField=restarts&sortOrder=descend&keyword=shop" \
  -H "Authorization: Bearer $TOKEN"

# 总览聚合
curl -s http://127.0.0.1:8080/api/overview -H "Authorization: Bearer $TOKEN"
```

需要验证 Kafka / Elasticsearch 时：

```bash
docker compose -f deploy/docker-compose.yml up -d kafka elasticsearch
# 启动后端时追加环境变量：
# KAFKA_BROKERS=127.0.0.1:19092 ES_URL=http://127.0.0.1:19200 REDIS_ADDR=127.0.0.1:16379 bash scripts/start-all.sh

# 把 MySQL 中的日志同步到 ES 索引 kcloudde-logs（便于验证日志检索）
go run deploy/scripts/seed-es.go

# 查看 Kafka 中的审计事件
docker exec kcloudde-kafka kafka-console-consumer.sh \
  --bootstrap-server kafka:9092 --topic kcloudde.audit --from-beginning
```

## P7 系统设置、Feature Flag、通知与审计

- 设置注册表：`services/system/cmd/server/settings_registry.go`；`PUT /api/system/settings/:key` 统一校验；Rancher 键逐项定级见 `docs/P7_SETTINGS_CLASSIFICATION.md`。
- Feature Flag：`system_features` 表与 `GET/PUT /api/system/features/:name`，26 个内置 Feature、依赖校验与锁定项（`token-hashing`）。
- API Token：`km_` Token 只存哈希，继承创建者权限与组，可指定 `clusterId` 与 `ttlMinutes`；旧版角色列表 Token 启动失效，手工清理 SQL 见 `deploy/mysql/migrations/20261229_p7.sql`。
- 用户通知：`GET /api/system/notifications?unread=`、`POST /:id/markRead`、`POST /markAllRead`；证书临期/CIS 扫描失败/备份 Stalled/升级失败/Agent 断连经 `/internal/notify` 写入。
- 审计：`audit-log-level` 0–3；网关审计中间件覆盖 `/api/*`、`/k8s/clusters/*`、`/v1/cluster-shell`、`/v1/pod-terminal`、`/v1/tool-proxy`；`AUDIT_LOG_FILE` 默认 `/tmp/kcloude-audit/audit.log`，按 `audit-log-maxage/maxbackup/maxsize` 轮换；支持 Kafka/Webhook/Syslog 转发。
- P7 迁移：已有库执行 `deploy/mysql/migrations/20261229_p7.sql`；种子由 `gen-seed.mjs` 重新生成。

## P9 托管集群与集群驱动

- 托管集群与 Kontainer 驱动复用 `services/provisioning`（9013），不安装 operator chart；托管集群记录复用 `provisioning_clusters`（`hosted=true`），新增 `provisioning_kontainer_drivers` 表。
- 接口：`GET/POST /api/provisioning/kontainer-drivers`、`POST /:id/activate|deactivate|refresh|delete`、`DELETE /:id`；`POST/GET/PUT/DELETE /api/provisioning/clusters[/:id]`（托管创建/导入/更新/刷新/删除，`DELETE` 支持 `{deleteFromCloud:false}` 仅移出平台）、`POST /api/provisioning/clusters/:id/refresh`。
- 云适配器通过环境变量覆盖端点用于本地模拟云验收：`AKS_API_BASE_URL`、`AZURE_AUTH_BASE_URL`、`EKS_API_BASE_URL`、`GKE_API_BASE_URL`、`GKE_AUTH_BASE_URL`；真实云凭据与云 API 未验收，详见 `docs/P9_DESIGN.md` 与 `docs/PENDING_ACCEPTANCE.md`。
- P9 迁移：已有库执行 `deploy/mysql/migrations/20261231_p9.sql`（新增 `provisioning_kontainer_drivers` 表与 `aks-refresh`/`eks-refresh`/`gke-refresh` 设置，默认 300 秒、0 关闭）；`gen-seed.mjs` 已更新并重新生成 `01_schema.sql`。

## 环境变量

完整清单与默认值见 [`.env.example`](.env.example)。常用项：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MYSQL_DSN` | `root:root@tcp(127.0.0.1:13306)/kcloudde?...` | MySQL 连接串 |
| `APP_ENV` | `dev` | 设为 `prod` 时强制校验 JWT 密钥等生产配置 |
| `JWT_SECRET` | `kcloudde-dev-secret-change-me` | JWT 签名密钥，生产必须修改 |
| `INTERNAL_TOKEN` | `kcloude-internal-dev-token` | 网关访问内部服务的共享令牌，生产必须修改 |
| `PUBLIC_URL` | `http://127.0.0.1:8080` | 浏览器访问地址，用于 OAuth/OIDC/SAML 回跳 |
| `AUTH_REFRESH_INTERVAL` | `30m` | LDAP/AD 外部用户组周期刷新间隔，最小 1 分钟 |
| `KUBECONFIG_ENC_KEY` | 派生自 `JWT_SECRET` | 加密保存集群 kubeconfig 的密钥，生产必须单独设置 |
| `ALLOW_PRIVATE_WEBHOOKS` | 空 | 仅本地联调设为 `1`，允许 Webhook 访问 127.0.0.1/内网地址（生产禁止） |
| `SMTP_HOST` / `SMTP_PORT` / `SMTP_USER` / `SMTP_PASSWORD` / `SMTP_FROM` | 空 / `587` | 邮件通知渠道 SMTP 配置；未配置时邮件测试返回 501 |
| `SVC_CLUSTER` | `http://127.0.0.1:9001` | 服务间获取集群凭据/列表时使用的 cluster 服务地址 |
| `GATEWAY_LISTEN` | `127.0.0.1:8080` | 网关监听地址 |
| `SECURITY_RPC_ADDR` | `127.0.0.1:8881` | 安全服务 Kitex 地址 |
| `REDIS_ADDR` | 空 | Redis 地址，设置后启用列表缓存 |
| `CLUSTER_SYNC_INTERVAL` | `5m` | 集群资源定时同步间隔，`0` 关闭定时同步 |
| `AUDIT_LOG_FILE` | `/tmp/kcloude-audit/audit.log` | 审计 JSONL 文件路径，轮换由 `audit-log-*` 设置控制 |
| `NO_DEFAULT_ADMIN` | 空 | 非空时启动不创建内置 admin（也可通过系统设置 `no-default-admin` 控制） |

### `.env` 文件

所有后端服务启动时会自动加载 `.env`：从进程工作目录逐级向上查找，依次尝试 `<目录>/.env` 与 `<目录>/deploy/.env`，取第一个存在的文件。所以 `cp .env.example .env` 之后，无论从仓库根目录、`deploy/` 还是 `services/<service>/` 启动都会生效。

- 容器 / systemd / 启动脚本已注入的环境变量**优先**，`.env` 只补缺，不会覆盖。
- 启动日志会输出从哪个文件加载了哪些变量（只打印变量名，不打印取值）；无法解析的行会连同行号一起提示并忽略。
- `go test` 的测试进程不加载 `.env`，避免本地配置影响测试结果。
| `KAFKA_BROKERS` | 空 | 逗号分隔，设置后发布审计事件并消费日志事件 |
| `KCLOUDE_LOG_TOPIC` | `kcloudde.logs` | 日志 Kafka topic（JSON：pod/level/msg/time/cluster/id），消费者写入 MySQL + ES |
| `LOGGING_KAFKA_BROKERS` | 空 | 安装 Logging 时自动创建到 Kafka 的 ClusterFlow / ClusterOutput；为空只安装组件、不创建流水线。必须是集群内 Pod 可达的地址 |
| `OBSERVABILITY_CHART_BASE_URL` | `https://charts.rancher.io/assets` | Monitoring / Logging / Alerting Drivers chart 下载根地址，离线环境指向镜像 |
| `CLUSTER_TOOL_CHART_BASE_URL` | 空（回退 `OBSERVABILITY_CHART_BASE_URL`） | 集群工具（Monitoring/Logging/Alerting Drivers/Istio/Gatekeeper/NeuVector/Longhorn）chart 下载根地址，离线环境指向镜像 |
| `OBSERVABILITY_KUBECTL_REPOSITORY` / `OBSERVABILITY_KUBECTL_TAG` | 空 | 覆盖 chart 内 kubectl hook 镜像；默认 kuberlr 在 Kubernetes 1.37 等新版本上找不到匹配 kubectl，安装会卡在 `patch-sa` hook |
| `ALERTMANAGER_POLL_INTERVAL` | `30s` | 从集群 Alertmanager 同步告警事件的轮询间隔，`0` 关闭后台轮询（仍可手动 `POST /api/observability/alertmanager/sync`） |
| `PROMETHEUS_URL` | 空 | 未安装 Monitoring 组件的集群查询指标时回退使用的外部 Prometheus 地址 |
| `SMS_WEBHOOK_URL` / `SMS_WEBHOOK_TOKEN` | 空 | 短信渠道依赖的 Webhook；未配置时短信测试返回 501「依赖未配置」 |
| `PRICE_CPU_CORE_HOUR` / `PRICE_MEM_GIB_HOUR` / `PRICE_STORAGE_GIB_MONTH` | `0.50` / `0.05` / `0.20` | 成本计量单价（元），按租户命名空间资源 request 估算 |
| `METERING_INTERVAL` | `5m` | 成本计量定时刷新周期 |
| `CATALOG_ALLOW_LOCAL` / `HELM_ALLOW_LOCAL` | 空 | 仅本地联调设为 `1`，允许 Git Catalog 使用本地/`file://` 仓库、允许 Helm 加载本地 Chart 路径 |
| `FLEET_MANAGEMENT_CLUSTER` | 空 | 覆盖 `fleet_settings.default.managementCluster`，指定运行 Fleet controller/agent 的已导入集群 |
| `FLEET_CHART_BASE_URL` | `https://charts.rancher.io/assets` | Fleet CRD/controller chart 镜像根地址；私有环境可指向内部 Chart 镜像 |
| `FLEET_RBAC_SYNC_INTERVAL` | `30s` | Auth 将 `inheritedFleetWorkspacePermissions` 同步为管理集群 Fleet Workspace RoleBinding 的周期；`0` 关闭 |
| `FLEET_TARGET_TOKEN_TTL` | `1h` | Agent-only 集群 Fleet 目标 ServiceAccount TokenRequest 有效期（最小 10 分钟） |
| `FLEET_TARGET_TOKEN_RENEW_BEFORE` | `20m` | Token 到期前提前续期窗口 |
| `FLEET_TARGET_TOKEN_RENEW_INTERVAL` | `1m` | Fleet 目标 Token 续期检查周期（最小 5 秒） |
| `ES_URL` / `ES_INDEX` | 空 / `kcloudde-logs` | ES 地址与日志索引 |
| `ES_AUDIT_INDEX` | `kcloudde-audit` | 审计日志 ES 索引（写入幂等，启动时自动回填历史数据） |
| `LOGIN_MAX_FAILURES` / `LOGIN_RATE_WINDOW` | `10` / `1m` | 网关登录失败限流阈值与时间窗口 |
| `<MODULE>_LISTEN` | 见上表 | 覆盖单个模块监听地址，如 `CLUSTER_LISTEN` |

## 集群工具（P10）

7 个集群工具统一通过 `services/workload` 的 `/api/workload/cluster-tools*` 管理（列表/values-schema/install/upgrade/configure/uninstall/remove-crds/launch），操作落库 `workload_helm_operations`（action `cluster-tool-*`），支持 `CLUSTER_TOOL_CHART_BASE_URL` 覆盖 chart 源与 `OBSERVABILITY_KUBECTL_REPOSITORY/TAG` 覆盖 chart 内 kubectl hook 镜像。P5 的 `/api/observability/stacks*` 路由委托到该实现并保持旧响应结构；Monitoring/Logging 页面 API 已切换到 cluster-tools。Istio VirtualService/DestinationRule 与 Gatekeeper ConstraintTemplate/Constraint 提供专属 live resource/CRUD 页面；NeuVector/Longhorn 提供状态与一次性票据 `/v1/tool-proxy` Launch。详见 `docs/P10_DESIGN.md`、`docs/P10_IMPLEMENTATION_NOTES.md` 与 `docs/PENDING_ACCEPTANCE.md`。

## 可观测性组件（Monitoring / Logging / Alerting Drivers）

三个组件都通过 `POST /api/observability/stacks/{install|configure|uninstall|remove-crds}` 管理，`GET /api/observability/stacks?cluster=<cluster>` 查看状态。版本固定为 Rancher v2.11 对齐版本（rancher-monitoring `106.0.0+up66.7.1-rancher.2`、rancher-logging `106.0.0+up4.10.0-rancher.1`、rancher-alerting-drivers `106.0.0`），只接受集群所有者及以上身份操作。

- **System 项目标签**：安装或升级时，`cattle-monitoring-system`、`cattle-logging-system` 会被打上 `field.cattle.io/projectId=system`。项目命名空间默认带 `np-default` NetworkPolicy，只放行同项目与 System 项目的流量；不归入 System 项目时 Prometheus 抓不到项目内的 Pod、Alertmanager 投不到项目内的接收器。已归属其他项目的命名空间不会被改动。
- **告警路由与 `namespace` 标签**：与 Rancher 一致，operator 给每条 AlertmanagerConfig 路由追加 `namespace="<配置所在命名空间>"` 匹配，而 PrometheusRule 产生的告警默认不带 `namespace` 标签（Rancher 默认 `enforcedNamespaceLabel` 为空，见 rancher/rancher#41585）。要让告警命中同命名空间的接收器，规则里需要显式写 `namespace: <命名空间>` 标签，或通过 `configure` 的 Helm 值覆盖 `prometheus.prometheusSpec.enforcedNamespaceLabel` / `alertmanager.alertmanagerSpec.alertmanagerConfigMatcherStrategy`（后者会让空匹配路由变成全集群兜底，需自行评估）。
- **集群级规则的归属**：与 Rancher 一致，集群所有者可以在 `cattle-monitoring-system` 创建集群级 PrometheusRule / AlertmanagerConfig，在 `cattle-logging-system` 创建 ClusterFlow / ClusterOutput（operator 要求它们必须位于控制命名空间）；其他系统命名空间仍只允许管理员修改，网关 RBAC 与下游 Kubernetes RBAC 仍是最终边界。
- **静默**：`POST /api/observability/alertmanager/silences` 与告警事件的 `silence` 动作都创建真实的 Alertmanager Silence；请求里的 `cluster` 只用于定位目标集群，不参与标签匹配。
- **卸载语义**：`uninstall` 只卸载主 chart 的 release，保留系统命名空间、CRD chart、用户创建的规则 / 流水线等自定义资源，并清理 Kcloude 随组件创建的辅助对象；`remove-crds` 是显式的破坏性操作，只删除该组件 chart 自带的 CRD（以及其下的自定义资源）。
- **Grafana**：通过 `POST /api/observability/grafana/ticket` 获取票据后经网关 `/v1/grafana/<cluster>/` 访问；项目成员（仅 Project 范围）没有 `services/proxy` 权限，会得到 403，与 Rancher 一致。
- **metrics.k8s.io**：Rancher Monitoring 的 prometheus-adapter 只提供 `custom.metrics.k8s.io`；`kubectl top` / 原生 HPA 依赖的 `metrics.k8s.io` 来自集群自身的 metrics-server。

## 接口约定

所有业务资源都遵循同一套 REST 形式，前缀 `/api/<module>/<resource>`：

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/<module>/<resource>` | 列表，查询参数 `page`、`pageSize`、`keyword`、`sortField`、`sortOrder`（`ascend`/`descend`）以及资源声明的筛选字段 |
| GET | `/api/<module>/<resource>/:id` | 详情（`:id` 为数据库主键，行内以 `_id` 返回） |
| POST | `/api/<module>/<resource>` | 创建，请求体为 JSON 对象 |
| PUT | `/api/<module>/<resource>/:id` | 部分更新，请求体字段与现有数据合并 |
| DELETE | `/api/<module>/<resource>/:id` | 删除 |

列表响应直接对接前端 `DataTablePage`：

```json
{ "code": 0, "message": "ok", "data": [ ... ], "total": 10, "page": 1, "pageSize": 8 }
```

其他接口响应为 `{ "code": 0, "message": "ok", "data": ... }`；出错时 HTTP 状态码与 `code` 一致。

- 登录：`POST /api/auth/login`，返回 `{ token, user }`；其余接口需带 `Authorization: Bearer <token>`。
- 授权：`platform-admin`/`admin` 拥有全部权限；`developer` 可写常规业务模块；其他角色只读（只读动作 POST 除外）；用户、角色、系统设置、开放 API 与集群导入仅管理员可写。
- 直接访问内部服务端口需携带 `X-Internal-Token` 请求头；正常请求应全部经由网关。
- 网关对非 GET 的成功请求异步调用 Kitex `WriteAudit` 写审计日志。
- `users` 资源隐藏 `passwordHash`；创建/更新时传 `password` 会自动用 bcrypt 加密。

## 认证 Provider 端到端测试

`services/auth/cmd/server` 内置了本地测试 IdP，实际走 HTTP 路由、OAuth2/OIDC 回调、LDAP Bind/Search、SAML AuthnRequest/Assertion ACS 校验、组同步和 Provider 注销流程。覆盖全部 15 个 Rancher v2.11 Provider：`local`、`github`、`googleoauth`、`azuread`、`activedirectory`、`openldap`、`freeipa`、`ping`、`adfs`、`keycloak`、`okta`、`shibboleth`、`oidc`、`keycloakoidc`、`genericoidc`。

测试需要指向一个专用的空 MySQL 数据库；未设置环境变量时自动跳过，不影响常规 `go test`：

```bash
cd services/auth
KCLOUDE_E2E_MYSQL_DSN='root:root@tcp(127.0.0.1:13306)/kcloudde_auth_e2e?parseTime=true&charset=utf8mb4&loc=Local' \
  go test ./cmd/server -run TestRancherProvidersEndToEnd -count=1 -v
```

测试会在该数据库中创建并清空所需认证表，请勿指向生产库或已有业务库。

## 数据初始化与重新生成

`deploy/mysql/init/01_schema.sql`、`02_seed.sql` 由脚本生成，仅包含表结构、管理员账号和基础配置，业务数据由真实 kubeconfig 导入：

```bash
node deploy/scripts/gen-seed.mjs
```

已有数据库升级到 P4b 时执行迁移脚本（新增 `fleet_cleanup_tasks`、删除已下线的 `delivery_gitops_apps`）：

```bash
docker exec -i kcloudde-mysql sh -c 'mysql -uroot -p"$MYSQL_ROOT_PASSWORD" kcloudde' < deploy/mysql/migrations/20261228_p4b.sql
```

`fleet` 服务启动时也会幂等补建 `fleet_cleanup_tasks`；`delivery_gitops_apps` 不再使用，旧数据不迁移。

已有数据库升级到 P6 时执行迁移脚本（新增平台备份、CIS 扫描、PSA 模板表，删除已下线的 `security_checks`、`ops_inspections`）：

```bash
docker exec -i kcloudde-mysql sh -c 'mysql -uroot -p"$MYSQL_ROOT_PASSWORD" kcloudde' < deploy/mysql/migrations/20261228_p6.sql
```

已有数据库升级到 P8/P9 时执行对应迁移脚本（P8 新增 12 张 `provisioning_*` 表；P9 新增 `provisioning_kontainer_drivers` 表与 `aks-refresh`/`eks-refresh`/`gke-refresh` 设置）：

```bash
docker exec -i kcloudde-mysql sh -c 'mysql -uroot -p"$MYSQL_ROOT_PASSWORD" kcloudde' < deploy/mysql/migrations/20261230_p8.sql
docker exec -i kcloudde-mysql sh -c 'mysql -uroot -p"$MYSQL_ROOT_PASSWORD" kcloudde' < deploy/mysql/migrations/20261231_p9.sql
```

P6 相关环境变量：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `BACKUP_DIR` | `/tmp/kcloude-backups` | 平台备份默认本地目录 |
| `BACKUP_MANAGEMENT_CLUSTER` | `orbstack` | 读取备份加密 Secret / S3 凭据 Secret 的管理集群 |
| `BACKUP_SECRET_NAMESPACE` | `default` | 管理集群中 Secret 的默认命名空间；Secret 名也可写成 `namespace/name` |
| `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` | 空 | S3 凭据兜底；优先使用 `storageLocation.s3.accessKeySecretName` / `secretKeySecretName` 指向的 Secret |
| `CIS_CHART_BASE_URL` | `https://charts.rancher.io/assets` | CIS chart 镜像根地址 |
| `CIS_CHART_VERSION` | `106.9.0+up8.11.0` | CIS chart 版本 |
| `ALLOW_PRIVATE_WEBHOOKS` | 空 | 本地联调设为 `1`，允许下载 127.0.0.1 上的 CIS chart 镜像与投递本地 Webhook |
| `SVC_SYSTEM` | `http://127.0.0.1:9011` | 证书到期通知调用系统服务 `/internal/notify` 的地址 |
| `SVC_PROVISIONING` | `http://127.0.0.1:9013` | 集群供给服务地址（网关转发与集群清理） |
| `PROVISIONING_ENC_KEY` | 空 | 供给凭据/Token/Agent manifest 加密密钥；未设置时回退 `KUBECONFIG_ENC_KEY` / `JWT_SECRET` |
| `KDM_URL` | 空 | KDM 元数据地址；未设置时读系统设置 `rke-metadata-config`，都为空使用内置离线版本 |
| `PROVISIONING_RECONCILE_INTERVAL` | `5s` | 供给控制器协调间隔 |
| `PROVISIONING_RETRY_BASE` | `2s` | 托管集群任务失败重试退避基数（最多 3 次） |
| `AKS_API_BASE_URL` / `AZURE_AUTH_BASE_URL` | 空 | AKS ARM / Azure AD 端点覆盖（本地模拟云验收用；留空使用真实云） |
| `EKS_API_BASE_URL` | 空 | EKS REST 端点覆盖（本地模拟云验收用） |
| `GKE_API_BASE_URL` / `GKE_AUTH_BASE_URL` | 空 | GKE REST / OAuth Token 端点覆盖（本地模拟云验收用） |

平台备份加密 Secret 示例（管理集群 `default` 命名空间，键 `key`）：`kubectl create secret generic backup-encryption --from-literal=key='<32+ 字节随机串>'`。S3 凭据 Secret 示例：`minio-access`（键 `accessKey`）与 `minio-secret`（键 `secretKey`）。

初始化 SQL 不再写入固定管理员口令；清空数据后首次启动安全服务会生成一次性密码：

```bash
docker compose -f deploy/docker-compose.yml down -v
docker compose -f deploy/docker-compose.yml up -d mysql redis
```

## 已实现与后续演进

已实现：
- 审计日志支持 ES 检索与异步双写，启动时自动回填历史数据，ES 异常自动回退 MySQL。
- 可观测性组件：按 Rancher v2.11 对齐版本安装 / 升级 / 配置 / 卸载 Monitoring、Logging、Alerting Drivers（Helm）；PrometheusRule、ServiceMonitor、PodMonitor、AlertmanagerConfig 与 Flow / Output / ClusterFlow / ClusterOutput 为真实集群资源；告警事件从集群 Alertmanager 同步，支持确认与 Alertmanager 静默；日志经 Logging 组件 → Kafka → ES / MySQL 进入日志中心。
- 通知渠道：Webhook、短信、邮件在依赖配置后真实发送，未配置的渠道返回明确的「依赖未配置」；审计记录中的目标地址脱敏保存。
- 网关登录失败限流（`LOGIN_MAX_FAILURES` / `LOGIN_RATE_WINDOW` 可配置，成功登录自动清零）。
- 集群支持真实 kubeconfig 导入并通过 kubectl 同步节点、工作负载、网络、配置、存储等资源。
- Rancher 风格 RBAC：RoleTemplate、GlobalRole、CRTB、PRTB 与内置角色；用户/组绑定会同步为下游 Kubernetes RoleBinding/ClusterRoleBinding。
- 业务资源写操作支持下游 Kubernetes impersonation，按当前登录用户/组执行真实 K8s RBAC。
- 租户按绑定集群物化为 Project；Namespace 绑定写入 Rancher 兼容 `field.cattle.io/projectId` 标签；Project 总配额与 Namespace ResourceQuota 支持校验、下发和 `usedLimit` 回写。
- 支持 Rancher v2.11 的 15 个认证 Provider 配置：OAuth2/OIDC/LDAP/AD/SAML 真实登录、回调、SAML ACS 校验、SAML SLO 注销跳转与响应校验、组同步与手工/周期刷新。
- P6 运维安全：平台数据备份/恢复（ResourceSet、本地/S3、AES-256-GCM、保留份数、维护模式 503；真实 MinIO 与全量 `kcloude-full` 恢复已验证）；CIS Benchmark（安装 rancher-cis-benchmark chart、ClusterScan/Profile/Report/Benchmark、周期扫描与失败告警、自定义巡检/安全扫描；真实 k3s provider 已验证）；PSA 模板与 Namespace 标签（restricted 拦截、系统命名空间排除）；TLS 证书到期列表、`CertificatesExpiring` 条件与条件变化通知（经系统通知渠道发送，相同条件不重复）；卷快照备份（`retentionCount`、任务落库、`batch`/`targetNamespace`、跨命名空间预置快照恢复；真实 VolumeSnapshot 已验证）。

后续演进（需要外部基础设施）：
- 各业务模块逐步接入 Kubernetes informer / watch 实时同步，替代手动导入触发同步；当前已接入的资源动作会通过 client-go 写回真实 K8s 集群。
- 漏洞扫描、OPA/Kyverno 准入、交互式 Pod 终端、Argo Rollouts/蓝绿金丝雀等能力需要对应外部组件或产品契约，当前页面与接口会明确拒绝而不伪造成功。
- 生产部署需替换 JWT 密钥、启用 HTTPS、给每个服务配置独立数据库账号并限制网络访问；多实例网关的登录限流建议切换为 Redis 共享计数。
