# KCloudDe 后端

Kubernetes 管理平台后端：Go + Hertz（HTTP）+ Kitex（RPC）+ MySQL，按需接入 Redis / Kafka / Elasticsearch。
前端在仓库根目录的 `kcloude-web/`，本目录放部署脚本、SQL 初始化脚本与历史文档。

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
  ├─▶ security       9006   users, roles, tenants, audit-logs, checks（同时提供 Kitex RPC）
  ├─▶ observability  9007   alert-rules, alert-events, logs
  ├─▶ ops            9008   backups, inspections
  ├─▶ delivery       9009   gitops-apps, releases
  ├─▶ operation      9010   cost-rows, invoices, tickets
  ├─▶ system         9011   settings
  └─▶ fleet          9012   fleet-settings, Fleet CRD 资源与 Workspace RBAC
```

- 每个模块一个目录、一个可执行进程、一个 HTTP 端口；模块之间不直接访问对方的数据表。
- 公共能力在 `common/`：MySQL 连接、通用 CRUD、Redis 缓存、Kafka 生产者、ES 日志检索、JWT、统一响应、Kitex 客户端。
- Kitex IDL 在 `idl/`，生成代码在 `kitex_gen/`（命令：`kitex -module kcloudde idl/security.thrift`）。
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
docker build -f kcloude-agent/Dockerfile -t kcloude-agent:dev .
```

注册 Token 与 kubeconfig Token 明文不会写入日志或列表；重置注册会立即使旧 Agent 凭据失效并断开当前隧道。

## 中间件使用决策

| 中间件 | 是否必需 | 用在哪 | 不可用时 |
| --- | --- | --- | --- |
| MySQL | 是 | 所有模块的数据存储 | 服务启动失败 |
| Redis | 否 | 通用列表查询缓存（15 秒 TTL + 版本号失效），写操作自增版本号 | 自动降级为直连 MySQL |
| Kafka | 否 | 安全服务发布 `kcloudde.audit` 审计事件；可观测性服务消费 `kcloudde.alerts` 告警事件落库 | 跳过发送 / 消费，核心流程仍可用 |
| Elasticsearch | 否 | 日志检索 `kcloudde-logs` 与审计日志检索 `kcloudde-audit`（`ES_URL` 配置后优先走 ES） | 回退 MySQL 查询 |
| 登录限流 | 否 | 网关按 IP + 用户名统计失败次数（默认 1 分钟 10 次，拒绝返回 429） | 仅内存计数，多实例部署需改共享存储 |

## 目录结构

```
backend/                       部署脚本与 SQL 初始化（各服务代码已迁移至根目录模块）
  deploy/
    docker-compose.yml         MySQL / Redis / Kafka / Elasticsearch
    mysql/init/01_schema.sql   建表脚本（自动生成）
    mysql/init/02_seed.sql     最小初始化数据（自动生成）
    scripts/gen-seed.mjs       生成建表与最小初始化 SQL
    scripts/hash-password.go   生成 bcrypt 密码哈希
    scripts/seed-es.go         将 MySQL 日志导入 ES（手动验证脚本）
  scripts/run-all.sh           编译并启动全部模块（本地开发）
  Makefile / .env.example

kcloude-gateway/               Hertz 网关（登录、鉴权、授权、转发、总览聚合、审计）
kcloude-auth/                  安全服务（用户/角色/租户/审计/检查 + Kitex RPC）
kcloude-cluster/               集群、节点、运维任务
kcloude-workload/              工作负载
kcloude-network/               网络
kcloude-storage/               存储
kcloude-config/                配置与密钥、HPA
kcloude-observability/         可观测性
kcloude-ops/                   运维与容灾
kcloude-delivery/              应用交付
kcloude-operation/             运营
kcloude-system/                系统设置
kcloude-fleet/                 Rancher Fleet 管理、GitRepo/Bundle/BundleDeployment 与 Workspace RBAC
kcloude-common/                公共库（config/db/cache/mq/search/auth/response/crud/middleware/netguard）
kcloude-api/                   Thrift IDL 与 Kitex 生成代码
```


## 快速开始

前置：Go 1.26+（各模块 `go.mod` 均为 `go 1.26.0`）、Node 20+、Docker。

```bash
cd backend

# 1. 启动 MySQL + Redis（Compose 使用 13306 / 16379 端口，避免和本机已有服务冲突）
docker compose -f deploy/docker-compose.yml up -d mysql redis

# 2. 启动全部后端模块（首次会编译；日志写入 backend/logs/）
REDIS_ADDR=127.0.0.1:16379 bash scripts/run-all.sh
```

验证：

```bash
# 首次启动会在 kcloude-auth 日志中输出 admin 的一次性随机初始密码；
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
# KAFKA_BROKERS=127.0.0.1:19092 ES_URL=http://127.0.0.1:19200 REDIS_ADDR=127.0.0.1:16379 bash scripts/run-all.sh

# 把 MySQL 中的日志同步到 ES 索引 kcloudde-logs（便于验证日志检索）
cd backend && go run deploy/scripts/seed-es.go

# 查看 Kafka 中的审计事件
docker exec kcloudde-kafka kafka-console-consumer.sh \
  --bootstrap-server kafka:9092 --topic kcloudde.audit --from-beginning
```

## 环境变量

完整清单与默认值见 [`backend/.env.example`](.env.example)。常用项：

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
| `GITOPS_SYNC_INTERVAL` | `5m` | GitOps 应用自动同步间隔，`0` 后仅手动同步 |

### `.env` 文件

所有后端服务启动时会自动加载 `.env`：从进程工作目录逐级向上查找，依次尝试 `<目录>/.env` 与 `<目录>/backend/.env`，取第一个存在的文件。所以 `cp .env.example .env` 之后，无论从 `backend/`、仓库根目录还是某个模块目录启动都会生效。

- 容器 / systemd / 启动脚本已注入的环境变量**优先**，`.env` 只补缺，不会覆盖。
- 启动日志会输出从哪个文件加载了哪些变量（只打印变量名，不打印取值）；无法解析的行会连同行号一起提示并忽略。
- `go test` 的测试进程不加载 `.env`，避免本地配置影响测试结果。
| `KAFKA_BROKERS` | 空 | 逗号分隔，设置后发布审计事件并消费告警事件 |
| `KCLOUDE_ALERT_TOPIC` | `kcloudde.alerts` | 告警事件 Kafka topic（JSON：rule/target/cluster/severity/value/status/time） |
| `KCLOUDE_LOG_TOPIC` | `kcloudde.logs` | 日志 Kafka topic（JSON：pod/level/msg/time/cluster/id），消费者写入 MySQL + ES |
| `PROMETHEUS_URL` | 空 | 配置后启用告警规则自动评估与表达式测试（Prometheus `/api/v1/query`） |
| `ALERT_EVAL_INTERVAL` | `30s` | 告警规则评估周期 |
| `PRICE_CPU_CORE_HOUR` / `PRICE_MEM_GIB_HOUR` / `PRICE_STORAGE_GIB_MONTH` | `0.50` / `0.05` / `0.20` | 成本计量单价（元），按租户命名空间资源 request 估算 |
| `METERING_INTERVAL` | `5m` | 成本计量定时刷新周期 |
| `GITOPS_ALLOW_LOCAL` | 空 | 仅本地联调设为 `1`，允许 GitOps 使用本地路径/`file://` 仓库 |
| `CATALOG_ALLOW_LOCAL` / `HELM_ALLOW_LOCAL` | 空 | 仅本地联调设为 `1`，允许 Git Catalog 使用本地/`file://` 仓库、允许 Helm 加载本地 Chart 路径 |
| `FLEET_MANAGEMENT_CLUSTER` | 空 | 覆盖 `fleet_settings.default.managementCluster`，指定运行 Fleet controller/agent 的已导入集群 |
| `FLEET_CHART_BASE_URL` | `https://charts.rancher.io/assets` | Fleet CRD/controller chart 镜像根地址；私有环境可指向内部 Chart 镜像 |
| `FLEET_RBAC_SYNC_INTERVAL` | `30s` | Auth 将 `inheritedFleetWorkspacePermissions` 同步为管理集群 Fleet Workspace RoleBinding 的周期；`0` 关闭 |
| `ES_URL` / `ES_INDEX` | 空 / `kcloudde-logs` | ES 地址与日志索引 |
| `ES_AUDIT_INDEX` | `kcloudde-audit` | 审计日志 ES 索引（写入幂等，启动时自动回填历史数据） |
| `LOGIN_MAX_FAILURES` / `LOGIN_RATE_WINDOW` | `10` / `1m` | 网关登录失败限流阈值与时间窗口 |
| `<MODULE>_LISTEN` | 见上表 | 覆盖单个模块监听地址，如 `CLUSTER_LISTEN` |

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

`kcloude-auth/cmd/server` 内置了本地测试 IdP，实际走 HTTP 路由、OAuth2/OIDC 回调、LDAP Bind/Search、SAML AuthnRequest/Assertion ACS 校验、组同步和 Provider 注销流程。覆盖全部 15 个 Rancher v2.11 Provider：`local`、`github`、`googleoauth`、`azuread`、`activedirectory`、`openldap`、`freeipa`、`ping`、`adfs`、`keycloak`、`okta`、`shibboleth`、`oidc`、`keycloakoidc`、`genericoidc`。

测试需要指向一个专用的空 MySQL 数据库；未设置环境变量时自动跳过，不影响常规 `go test`：

```bash
cd kcloude-auth
KCLOUDE_E2E_MYSQL_DSN='root:root@tcp(127.0.0.1:13306)/kcloudde_auth_e2e?parseTime=true&charset=utf8mb4&loc=Local' \
  go test ./cmd/server -run TestRancherProvidersEndToEnd -count=1 -v
```

测试会在该数据库中创建并清空所需认证表，请勿指向生产库或已有业务库。

## 数据初始化与重新生成

`deploy/mysql/init/01_schema.sql`、`02_seed.sql` 由脚本生成，仅包含表结构、管理员账号和基础配置，业务数据由真实 kubeconfig 导入：

```bash
cd backend && make seed
```

初始化 SQL 不再写入固定管理员口令；清空数据后首次启动安全服务会生成一次性密码：

```bash
docker compose -f deploy/docker-compose.yml down -v
docker compose -f deploy/docker-compose.yml up -d mysql redis
```

## 已实现与后续演进

已实现：
- 审计日志支持 ES 检索与异步双写，启动时自动回填历史数据，ES 异常自动回退 MySQL。
- 可观测性服务消费 Kafka 告警事件（`KCLOUDE_ALERT_TOPIC`）并幂等写入告警事件表。
- 网关登录失败限流（`LOGIN_MAX_FAILURES` / `LOGIN_RATE_WINDOW` 可配置，成功登录自动清零）。
- 集群支持真实 kubeconfig 导入并通过 kubectl 同步节点、工作负载、网络、配置、存储等资源。
- Rancher 风格 RBAC：RoleTemplate、GlobalRole、CRTB、PRTB 与内置角色；用户/组绑定会同步为下游 Kubernetes RoleBinding/ClusterRoleBinding。
- 业务资源写操作支持下游 Kubernetes impersonation，按当前登录用户/组执行真实 K8s RBAC。
- 租户按绑定集群物化为 Project；Namespace 绑定写入 Rancher 兼容 `field.cattle.io/projectId` 标签；Project 总配额与 Namespace ResourceQuota 支持校验、下发和 `usedLimit` 回写。
- 支持 Rancher v2.11 的 15 个认证 Provider 配置：OAuth2/OIDC/LDAP/AD/SAML 真实登录、回调、SAML ACS 校验、SAML SLO 注销跳转与响应校验、组同步与手工/周期刷新。

后续演进（需要外部基础设施）：
- 各业务模块逐步接入 Kubernetes informer / watch 实时同步，替代手动导入触发同步；当前已接入的资源动作会通过 client-go 写回真实 K8s 集群。
- Helm 安装/升级/回滚、短信、漏洞扫描、OPA/Kyverno 准入、交互式 Pod 终端、Argo Rollouts/蓝绿金丝雀等能力需要对应外部组件或产品契约，当前页面与接口会明确拒绝而不伪造成功。
- 生产部署需替换 JWT 密钥、启用 HTTPS、给每个服务配置独立数据库账号并限制网络访问；多实例网关的登录限流建议切换为 Redis 共享计数。
