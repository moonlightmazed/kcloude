# KCloudDe 后端

Kubernetes 管理平台后端：Go + Hertz（HTTP）+ Kitex（RPC）+ MySQL，按需接入 Redis / Kafka / Elasticsearch。
前端在仓库根目录的 `kcloudde-web/`，本目录只放后端代码。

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
  └─▶ system         9011   settings
```

- 每个模块一个目录、一个可执行进程、一个 HTTP 端口；模块之间不直接访问对方的数据表。
- 公共能力在 `common/`：MySQL 连接、通用 CRUD、Redis 缓存、Kafka 生产者、ES 日志检索、JWT、统一响应、Kitex 客户端。
- Kitex IDL 在 `idl/`，生成代码在 `kitex_gen/`（命令：`kitex -module kcloudde idl/security.thrift`）。
- 数据表采用「固定列 + JSON 摘要」：`id`、`name`（用于关键字）、`data JSON`（Kubernetes 对象摘要）。关键字、筛选、排序都走白名单字段，SQL 全部参数化。

## 中间件使用决策

| 中间件 | 是否必需 | 用在哪 | 不可用时 |
| --- | --- | --- | --- |
| MySQL | 是 | 所有模块的数据存储 | 服务启动失败 |
| Redis | 否 | 通用列表查询缓存（15 秒 TTL + 版本号失效），写操作自增版本号 | 自动降级为直连 MySQL |
| Kafka | 否 | 安全服务 `WriteAudit` 写入审计日志后异步发布 `kcloudde.audit` 事件 | 跳过发送，只落 MySQL |
| Elasticsearch | 否 | 可观测性模块日志检索（`ES_URL` 配置后优先走 ES） | 回退 MySQL 查询 |

## 目录结构

```
backend/
  common/           公共库（config, db, cache, mq, search, auth, response, crud, rpc）
  idl/              Thrift IDL
  kitex_gen/        Kitex 生成代码
  gateway/          Hertz 网关（登录、鉴权、转发、总览聚合、审计）
  services/
    cluster/  workload/  network/  storage/  config/  security/
    observability/  ops/  delivery/  operation/  system/
  deploy/
    docker-compose.yml         MySQL / Redis / Kafka / Elasticsearch
    mysql/init/01_schema.sql   建表脚本（自动生成）
    mysql/init/02_seed.sql     初始化数据（自动生成）
    scripts/gen-seed.mjs       从前端 mock 数据生成 SQL
    scripts/hash-password.go   生成 bcrypt 密码哈希
  scripts/run-all.sh  编译并启动全部模块
  Makefile
  .env.example
```

## 快速开始

前置：Go 1.23+、Node 20+、Docker。

```bash
cd backend

# 1. 启动 MySQL + Redis（Compose 使用 13306 / 16379 端口，避免和本机已有服务冲突）
docker compose -f deploy/docker-compose.yml up -d mysql redis

# 2. 启动全部后端模块（首次会编译；日志写入 backend/logs/）
REDIS_ADDR=127.0.0.1:16379 bash scripts/run-all.sh
```

验证：

```bash
# 登录（默认管理员 admin / admin123）
curl -s -X POST http://127.0.0.1:8080/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin123"}'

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

见 [`backend/.env.example`](.env.example)。常用项：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MYSQL_DSN` | `root:root@tcp(127.0.0.1:13306)/kcloudde?...` | MySQL 连接串 |
| `JWT_SECRET` | `kcloudde-dev-secret-change-me` | JWT 签名密钥，生产必须修改 |
| `GATEWAY_LISTEN` | `127.0.0.1:8080` | 网关监听地址 |
| `SECURITY_RPC_ADDR` | `127.0.0.1:8881` | 安全服务 Kitex 地址 |
| `REDIS_ADDR` | 空 | Redis 地址，设置后启用列表缓存 |
| `KAFKA_BROKERS` | 空 | 逗号分隔，设置后发布审计事件 |
| `ES_URL` / `ES_INDEX` | 空 / `kcloudde-logs` | ES 地址与日志索引 |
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
- 网关对非 GET 的成功请求异步调用 Kitex `WriteAudit` 写审计日志。
- `users` 资源隐藏 `passwordHash`；创建/更新时传 `password` 会自动用 bcrypt 加密。

## 数据初始化与重新生成

`deploy/mysql/init/01_schema.sql`、`02_seed.sql` 由脚本从前端 mock 数据生成：

```bash
cd backend && make seed
```

修改 mock 数据或默认管理员密码后重新生成，并重新初始化 MySQL（会清空已有数据，按需执行）：

```bash
docker compose -f deploy/docker-compose.yml down -v
docker compose -f deploy/docker-compose.yml up -d mysql redis
```

## 已知取舍与后续

- 当前数据为 mock 摘要，尚未接入真实 Kubernetes API；后续需要为各模块增加 informer / 同步任务，把集群对象写入对应表。
- 审计日志的 ES 检索、告警事件消费、登录限流尚未实现；Redis 只用于列表缓存。
- 通用 CRUD 适用于列表型资源；升级集群、备份恢复、GitOps 同步等动作类接口应作为各模块的自定义接口补充。
- 生产部署需替换 JWT 密钥、启用 HTTPS、给每个服务配置独立数据库账号并限制网络访问。
