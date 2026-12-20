# KCloudDe（kcloude）项目问题扫描与修复报告

> 扫描日期：2026-12-20  
> 扫描范围：仓库全部 Go 模块（14 个 `kcloude-*` 模块 + `backend`）、前端 `kcloude-web`、SQL/部署脚本、文档。  
> 扫描方式：静态代码审查 + 全量构建（`go build ./...` × 14、`go vet`、`npm run build`）+ 关键逻辑核对。  
> 说明：本次未连接 MySQL / Redis / Kafka / ES / 真实 Kubernetes 集群做端到端运行验证，涉及运行期的结论均来自代码路径分析。

---

## 一、总体结论

1. **能编译，但不能算可用**：后端 14 个 Go 模块 `go build ./...` 全部通过，`go vet` 只报告依赖库告警；前端 `npm run build` 通过（有 1.2MB 单 chunk 告警）。但编译通过主要因为大量“骨架”是合法空包（`doc.go`），而真正的业务逻辑全部堆在各模块的 `cmd/server/main.go` 中。
2. **大量页面/接口是“假实现”**：只有 Deployment 的创建/删除/扩缩容/重启/回滚/改镜像、集群 kubeconfig 导入（部分资源同步）真正接触了 `kubectl`；其余 StatefulSet、DaemonSet、Job、CronJob、Helm、Service、Ingress、NetworkPolicy、PVC/SC/快照、ConfigMap/Secret、HPA、备份/巡检、GitOps/发布、账单/工单、安全扫描、告警、日志、通知、API Token 等，要么只改数据库字段，要么返回硬编码的日志/事件/终端输出，要么根本没有数据来源。
3. **存在高危安全缺陷**：没有任何 RBAC/授权校验；禁用用户/改角色后旧 JWT 仍有效 8 小时；默认 JWT 密钥写死在代码中；`security_users` 存在 `passwordHash` 批量赋值漏洞；后端服务直接端口可绕过网关伪造 `X-Auth-User`；Webhook/通知存在 SSRF；默认管理员密码 `admin123` 明示在登录页与 README。
4. **架构与数据一致性问题和“微服务”目标冲突**：cluster 服务直接跨模块删除/重写 workload、network、config、storage 的表；导入集群的 kubeconfig 用完即删，导致只有本机默认 kubeconfig 生效；网关 5 秒超时会直接打断长耗时导入；各模块的 `internal/{api,handler,model,repository,router,service}` 全部是 2 行占位注释。
5. **工程化基本空白**：全仓库 0 个测试文件；`migrations/` 全是 `.gitkeep`；没有 CI；`kcloude-operation` 缺 Dockerfile；仓库里遗留了 16MB 的未跟踪编译产物 `kcloude-operation/server`；`backend/common/*` 是空目录；`backend/README.md` 与 `docs/ANALYSIS_PROMPT.md` 描述的目录仍是旧结构。

**可复用的正确部分**：通用 CRUD 的 SQL 使用了参数化和字段白名单，未发现直接 SQL 注入；`security_users` 列表/详情/动作输出有 `passwordHash` 隐藏逻辑；seed 中管理员口令哈希经校验确实对应 `admin123`；SQL 建表清单与 Go 中注册的 35 张表一致；Hertz 静态路由优先级经实测能正确覆盖 `/:resource` 通配路由（`/api/system/webhook-config`、`/api/security/scan` 不会被误匹配）。

---

## 二、P0 — 安全与阻断级问题

### S1. 完全没有授权（RBAC）校验
- **位置**：`kcloude-common/middleware/auth.go`、`kcloude-gateway/cmd/server/proxy.go:101`、各服务 `cmd/server/main.go`
- **问题**：网关只验证 JWT 有效性，然后把所有请求（包括 `PUT/DELETE/POST` 用户、角色、设置、扩缩容、删除集群等）放行；`X-Auth-Roles` 虽被转发但没有任何服务检查；`roles`、`tenants`、`clusters` 字段形同虚设；安全服务扫描、系统设置等接口任何登录用户都能调用。
- **影响**：任意只读账号（甚至普通租户用户）可以创建管理员、重置他人密码、删除资源、修改设置、触发集群操作。
- **修复**：
  1. 定义角色-权限矩阵（模块/资源/动作，以及可访问集群范围），放在 `kcloude-auth` 或公共包。
  2. 在网关或每个服务入口统一执行授权：校验 `roles` 对应权限、校验用户 `clusters` 与目标集群匹配；写操作同时校验系统命名空间只读。
  3. 校验不能只信 JWT 里的旧 claims，需结合用户当前状态/角色（见 S2）。
  4. 为 CRUD 动作与特殊接口补充授权单元测试。

### S2. JWT 无状态导致禁用/改密/改角色不生效，无法登出吊销
- **位置**：`kcloude-auth/internal/rpc/handler.go:107-136`、`kcloude-auth/cmd/server/main.go:44-51`（disable/enable）、`kcloude-web/src/store/useAppStore.js:16-19`
- **问题**：`VerifyToken` 只解析 JWT，不查数据库状态，也不检查 token 黑名单；`disable` 用户、`resetPassword`、改角色后旧 token 在 8 小时 TTL 内仍可用；前端“退出登录”只清 localStorage，没有 `/api/auth/logout`。
- **修复**：
  1. 登录签发带 `jti`、`tokenVersion` 或会话 ID 的 token，签发时把用户版本号/状态缓存到 Redis（可选）并在 `VerifyToken` 校验；禁用、改密、删角色时自增用户 `tokenVersion` 并注销会话。
  2. 实现 `POST /api/auth/logout`，将当前 token 的 `jti` 加入 Redis/内存黑名单（Redis 不可用时至少校验数据库状态）。
  3. 每次校验至少查用户 `status` 与角色是否变化；TTL 改为读取 `sessionTimeout` 设置（见 B10）。

### S3. 默认 JWT 密钥、默认管理员弱口令暴露
- **位置**：`kcloude-common/config/config.go:34-36`、`backend/deploy/mysql/init/02_seed.sql`、`kcloude-web/src/pages/Login.jsx:59`、`backend/README.md:76`
- **问题**：`JWT_SECRET` 默认值是公开的 `kcloude-dev-secret-change-me`；仓库内固定管理员口令 `admin123`，登录页直接展示演示账号密码。
- **修复**：
  1. 生产模式（如 `APP_ENV=prod`）检测到默认密钥或未设置时启动失败。
  2. seed 脚本不写死固定口令；首次启动生成随机管理员密码输出到日志/要求首登强制改密。
  3. 登录页移除演示密码提示（或仅在 dev 构建显示）；README 注明仅本地开发使用。

### S4. `security_users` 批量赋值与密码策略缺失
- **位置**：`kcloude-auth/cmd/server/main.go:52-76`、`kcloude-auth/cmd/server/main.go:65-76`（`BeforeWrite`）、`kcloude-common/crud/crud.go:411-467`（Update）
- **问题**：
  - `BeforeWrite` 只处理 `password` 字段，但 PUT/POST 仍可直接传入 `passwordHash` 覆盖数据库哈希（`Update` 会把 body 合并进 current）。
  - 创建用户不要求密码；`resetPassword` 未传密码时使用硬编码 `KubeMan@123` 且无最小长度校验；只有个人资料改密校验 6 位。
  - `users` 无用户名唯一约束，登录查询 `LIMIT 1`，可创建重复用户导致登录命中任意记录。
- **修复**：
  1. `BeforeWrite` 中一律 `delete(body, "passwordHash")`，只接受 `password` 并经 bcrypt 生成；同时为角色/状态等字段定义允许修改的白名单（或 service 层 DTO）。
  2. 创建用户与重置密码强制校验密码长度/复杂度（读取 `passwordPolicy` 设置）；去掉默认密码。
  3. `security_users` 增加 `username` 唯一索引（或唯一生成列），创建时检查重复。
  4. 个人资料修改密码时要求验证旧密码。

### S5. 后端服务可直接访问，`X-Auth-User` 可伪造
- **位置**：`kcloude-common/crud/crud.go:126-128`、`kcloude-auth/cmd/server/main.go:269-351`、`kcloude-gateway/cmd/server/proxy.go:132-137`
- **问题**：所有业务服务 HTTP 端口 9001-9011 自身不做认证；`/api/security/profile` 直接信任网关转发的 `X-Auth-User`。虽然监听 `127.0.0.1`，但本机任意进程可直接调用服务绕过网关，甚至伪造 `X-Auth-User` 读写个人资料。网关内部聚合请求（`count`/`listRows`/`webhookURL`）也不带任何认证。
- **修复**：
  1. 服务间调用改为 Kitex RPC 或增加内部签名/短期服务令牌（mTLS 更佳），服务拒绝来自非网关的带用户身份头部的请求。
  2. 不信任明文 `X-Auth-User` 头，网关转发时附加 HMAC 签名（含时间戳）；或 profile 接口走 Kitex。
  3. 生产环境仅暴露网关端口，服务端口绑定内网/容器网络并加网络策略。

### S6. SSRF：Webhook / 通知测试可请求任意 URL
- **位置**：`kcloude-system/cmd/server/main.go:365-412`、`kcloude-gateway/cmd/server/webhook.go`、`kcloude-system/cmd/server/main.go:414-472`
- **问题**：`/api/system/webhook/test` 直接把用户输入的 `url` 作为 POST 目标；网关写操作也会向系统设置里的 `webhookUrl` 发请求（只校验 `http(s)` 前缀），可被用来访问内网/云元数据地址（如 `169.254.169.254`），且没有超时后的重试/队列限制。
- **修复**：限制 Webhook 目标（仅允许管理员配置/测试；解析 DNS 后拒绝私有、回环、链路本地地址，防 DNS rebinding；限制响应大小与超时；必要时走独立代理/出口白名单）。通知渠道同理。

### S7. 命令参数注入 / 输入校验缺失
- **位置**：`kcloude-workload/cmd/server/k8s.go:43-66`、`kcloude-cluster/cmd/server/main.go:1205-1221`、`kcloude-common/crud/crud.go`
- **问题**：虽然使用 `exec.CommandContext` 传参而非 shell（无 shell 注入），但数据库中的 `name`、`namespace`、`cluster` 直接拼成 `kubectl` 参数，若以 `--` 开头可被当作 kubectl 选项（参数注入）；也未校验 Kubernetes DNS 名称/命名空间格式。CRUD 通用 Create/Update 无 schema 校验（任意字段、空名称、超长名称均可写入）。
- **修复**：对所有 K8s 输入做 DNS-1123 校验，拒绝以 `-` 开头的值；使用 client-go 替代 CLI（从根本上消除参数解析问题）；为每个资源定义请求 DTO 并在 service 层校验长度/枚举/必填。

### S8. 服务无 panic 恢复与超时/请求体限制
- **位置**：`kcloude-common/crud/crud.go:126-132`
- **问题**：业务服务只配置了 `server.Default(WithHostPorts)`，未像网关一样挂 `recovery.Recovery()`，未设置读写超时和请求体上限；handler 内 panic 会影响服务进程，慢请求/大请求可耗尽资源。
- **修复**：统一在 `crud.Serve` 挂恢复中间件、设置 `WithReadTimeout`/`WithWriteTimeout`/`WithMaxRequestBodySize`、增加请求日志与统一错误处理。

---

## 三、P1 — 核心业务逻辑“不通”或“假实现”

### B1. 导入的 kubeconfig 未持久化，多集群实际不可用
- **位置**：`kcloude-cluster/cmd/server/main.go:1171-1203`（`prepareKubeconfig`）、`:1394-1479`（`importKubeconfig`）、`kcloude-workload/cmd/server/k8s.go:20-66`（`kubeconfigFile`/`runKubectl`）
- **问题**：
  - 导入时把 kubeconfig 写入临时文件，函数结束即 `os.Remove`；数据库只存 `kubeconfigContext/kubeconfigCluster/apiServer`，不保存 kubeconfig 内容。
  - workload 服务所有 K8s 操作读取本机 `KUBECONFIG`/`~/.kube/config`，并把 `cluster` 字段直接当 `--context` 使用；对远程/自定义 kubeconfig 集群的创建、扩缩容、删除都会失败或操作到错误集群。
  - cluster 模块与 workload 模块各写一套 `runKubectl`、Kube 结构体、时间/资源格式化，行为不一致（cluster 的 `runKubectl` 忽略请求 ctx）。
  - Dockerfile 最终阶段是 `alpine` 仅复制二进制，没有 `kubectl`、CA 证书，也没有挂载 kubeconfig —— 容器化部署后所有 K8s 功能必然失败。
- **修复**：
  1. 建立统一 `kcloude-common/k8s`（或独立包）基于 `client-go` 的客户端管理：按集群 ID 解析 kubeconfig/context，使用动态 client/DynamicInformer，彻底移除 `exec kubectl`。
  2. kubeconfig 加密后持久化（数据库加密列或 Secret Manager/KMS），提供导入/轮换/删除接口；接口返回不泄露敏感内容。
  3. 所有模块通过 `clusterID` 调用统一客户端；请求携带集群参数并在后端校验当前用户可访问该集群。
  4. 镜像补齐 CA 证书（若仍保留 kubectl 则需安装 kubectl），使用非 root 用户运行。

### B2. 网关 5 秒超时打断长耗时操作，且上下文取消不一致
- **位置**：`kcloude-gateway/cmd/server/main.go:40`、`kcloude-cluster/cmd/server/main.go:1205-1221`（`context.Background`）、`kcloude-gateway/cmd/server/proxy.go:101-164`
- **问题**：网关 `http.Client` 全局 5s 超时；`POST /api/cluster/import-kubeconfig` 内部顺序执行十余次 `kubectl get`（单次上限 10~25s），几乎必然超过 5s。网关超时返回 502，但 cluster 的 `runKubectl` 用 `context.Background()` 不随请求取消，导入仍在后台继续写库，前端显示失败但部分数据已写入；导入过程中可能产生半同步状态。
- **修复**：
  1. 导入改为异步任务：接口立即返回 task ID，后台执行并记录进度，前端轮询任务状态；任务加每集群互斥锁、幂等处理与失败回滚/补偿。
  2. 所有下游请求传递请求 ctx（使用 client-go 的 ctx），按操作类型设置合理超时；网关对导入/长任务单独配置超时或异步化。
  3. 同步结果与错误分级返回（部分资源失败时可继续可重试）。

### B3. 跨模块直接写表、全量删插，破坏数据归属与一致性
- **位置**：`kcloude-cluster/cmd/server/main.go:631-672`（`syncTable`）、`:696-1148`（`syncKubeResources`）、`:1481-1494`（`invalidateResourceCache`）
- **问题**：
  - cluster 服务直接 `DELETE`/`INSERT` workload、network、config、storage 模块的表（`workload_deployments`、`workload_pods`、`network_services`、`config_hpas` 等 15 张表），违反 `docs/ANALYSIS_PROMPT.md` “禁止跨模块直接写别人的表”的硬约束。
  - 每次导入按 cluster 删除全部行再重新插入：数据库主键 `_id` 全部变化；用户在 Deployment 上设置的 `metrics`（扩缩容指标）、HPA 策略行的 `metrics` 等平台字段被覆盖丢失；UI 里手工创建/编辑的数据也会被清掉。
  - 每张表独立事务，中途失败会留下已同步部分表、未同步其他表的不一致状态；没有并发互斥；`SELECT id, data FROM table` 全表扫描后内存过滤。
  - 缓存失效靠手工枚举 15 张表的 `Bump`，漏掉新表即出现缓存不一致。
- **修复**：
  1. 明确表归属：同步数据由各模块自己的同步器/接口写入（通过 Kitex/RPC 或定义内部 API），或引入统一 `kcloude-sync` 服务；禁止跨模块写表。
  2. 以 K8s 资源 UID（或 `cluster + namespace + name` 唯一键）做 upsert，只更新 K8s 来源字段，保留平台扩展字段（metrics、labels 等）。
  3. 导入做 diff 同步（计算新增/更新/删除集合），整体放在可回滚流程/任务状态机中；按集群加互斥锁。
  4. 查询按 cluster 过滤并建立索引；内存中分页/流式处理。
  5. 为每个模块提供统一的缓存失效入口（如 `pkg.CacheVersion.Bump(table)`）。

### B4. 同步覆盖不完整 + 种子数据缺失，多数页面天然为空
- **位置**：`kcloude-cluster/cmd/server/main.go:696-1148`、`backend/deploy/mysql/init/02_seed.sql`、`backend/deploy/scripts/gen-seed.mjs:51-79`
- **问题**：
  - `syncKubeResources` 只同步 deployments/pods/statefulsets/daemonsets/jobs/cronjobs/services/ingresses/configmaps/secrets/pvcs/storageclasses/hpas；**未同步 NetworkPolicy、VolumeSnapshot、Helm 应用、日志、告警规则/事件、安全检查、备份、GitOps/发布、账单/工单、租户**。
  - `02_seed.sql` 仅 12 行（admin、1 个角色、10 个设置），其余 30 张业务表无任何初始化数据，且这些模块多数又没有真实数据来源（见 B5-B10），导致多租户、安全扫描、告警规则/事件、日志、备份、巡检、GitOps、发布、账单、工单等页面首启全空。
  - README 声称“业务数据由真实 kubeconfig 导入”，与上述覆盖范围不符。
- **修复**：
  1. 逐页确认数据归属：哪些来自 K8s（补全同步器：NetworkPolicy、Snapshot、Helm 等），哪些是平台业务数据（提供 demo seed 或创建入口）。
  2. 提供可选的 `03_demo_seed.sql`（仅 dev/demo 环境）给平台类页面演示数据；生产不灌假数据。
  3. 更新 `gen-seed.mjs` 自动生成表结构/索引/种子，并在 README 写清每页数据来源。

### B5. 工作负载：只有 Deployment 部分动作是真的，其余为 DB 模拟 / 编造输出
- **位置**：`kcloude-workload/cmd/server/main.go:53-399`、`kcloude-workload/cmd/server/k8s.go`
- **问题**：
  - 仅 `deployments` 配置了 `BeforeCreate/BeforeDelete` 和真实 `kubectl` 动作（scale/restart/rollback/image）。`pods`、`statefulsets`、`daemonsets`、`jobs`、`cronjobs`、`helm-apps` 的创建、扩缩容、重启、重试、触发、暂停、删除全部只改 DB；删除 Pod/STS/DS/Job 不会删除 K8s 资源，下次导入又出现。
  - `pods` 的 `logs`/`terminal`/`events`、`deployments`/`jobs` 的日志、`helm-apps` 的 values/history 返回**硬编码或拼装的假内容**（如终端固定 `uid=0(root)`)；UI 却按真实终端/日志展示。
  - `statefulsets`/`daemonsets`/`jobs`/`cronjobs`/`helm-apps` 创建前端带 `status: Running` 等假状态；`helm-apps` 升级/回滚只追加 history 字符串，不调用 helm/K8s。
  - 只有 Deployment 场景下 `deploymentBeforeCreate` 使用本机 kubeconfig（见 B1），且 `kubectl create deployment` 后如果 DB 插入失败会产生孤儿资源；删除同理无法原子补偿。
  - 前端“YAML 导入”用正则只提取 4 个字段，且把 `replicas` 传成 `"n/n"` 字符串，后端 `crud.Int` 解析失败回退为 1，其余 YAML 字段全部丢弃（`workloads.jsx:133-161`）。
- **修复**：
  1. 用 client-go 为上述资源实现真实 CRUD/动作；所有写操作成功后同步/更新本地缓存，失败时补偿或标记待同步。
  2. 日志/终端/事件从真实 K8s API（Pod logs、exec、events）读取，需要权限校验与连接超时；无权限或集群不可达时明确报错，不要返回假数据。终端建议改用 WebSocket 流式实现。
  3. 暂时未实现的模块在前端禁用写操作并标注“只读/未接入”，后端返回 501，避免假成功。
  4. YAML 导入改为后端接收原始 YAML，用 `kubectl apply`/client-go 动态解码执行，前端只负责上传。
  5. 修复 Deployment 状态判定：`desired==0` 不应判为 Degraded；`ReadyReplicas < desired` 应体现 Degraded/Updating 区分，否则首页“Degraded Deployment”统计永远为 0；Pod 状态要考虑 terminated 容器原因。

### B6. 集群管理/节点/运维动作多为假操作，删除不级联
- **位置**：`kcloude-cluster/cmd/server/main.go:37-177`、`:1254-1316`、`kcloude-cluster/cmd/server/main.go:1481-1519`、`kcloude-web/src/pages/cluster.jsx`
- **问题**：
  - `clusters` 的 `selfcheck` 只根据库内 status/readyNodes 文本推断“自检结果”；`upgrade` 只改 `version` 字段并插一条“成功”运维记录，未真正升级集群。
  - `nodes` 的 `cordon/uncordon/drain` 只改数据库字段（drain 直接把 pods/cpu/mem 清零并写 taint）；前端“扩容节点/新建集群”只插一条 DB 记录，不会实际创建/加入节点或集群，却显示成功。
  - `nodeToMap` 把节点 `cpu/mem` 硬编码为 0，`importKubeconfig` 把集群 `cpu/mem/disk` 硬编码为 0；首页与监控中心永远显示 0%。
  - 删除集群只删 `cluster_clusters` 一条记录，不删除 `cluster_nodes` 及各模块下该集群的同步数据，留下孤儿数据。
  - `ops` 任务 `rerun`/`logs` 为编造输出。
- **修复**：
  1. `selfcheck` 接入真实节点/组件状态检查（或明确是只读健康巡检）；`upgrade` 若暂不支持则禁用并返回 501，不要伪造成功。
  2. node cordon/uncordon/drain 使用 client-go 真实执行（drain 需 eviction 与 PDB 处理）；节点扩容/集群新建如无云平台能力，移除“创建”入口，只保留“导入 kubeconfig”。
  3. 删除集群实现级联清理（自身节点/运维记录 + 调用其他模块/统一同步清理），并校验当前用户权限。
  4. 指标接入 metrics-server/Prometheus；拿不到时显示 `-`/N/A，不要展示 0% 误导。

### B7. HPA 自动扩缩容是“自娱自乐”
- **位置**：`kcloude-config/cmd/server/main.go:147-329`、`kcloude-web/src/pages/config.jsx:116-389`
- **问题**：
  - `evaluateHPA` 使用的 `current`/`threshold` 是用户在表单里手填并存进 JSON 的静态值，没有任何真实指标采集；后台循环 `hpaAutoEvaluateLoop` 每 30s 只读库计算，也不会调用 K8s 修改 Deployment 副本。
  - 集群导入写入的 `config_hpas` 没有 `metrics` 数组，`evaluateAllHPAs` 直接跳过；用户创建的 HPA 下次导入又被 `syncTable` 全量覆盖清空（见 B3）。
  - 创建/更新未校验 `min <= max`、`current` 范围、`target` 格式。
  - 定时循环没有优雅退出；每次评估都整表读取。
- **修复**：
  1. 引入 metrics-server/Prometheus 查询真实 CPU/内存/IO 指标；
  2. 评估结果通过 client-go patch 目标 Deployment/HPA 的 `scale` 子资源；或转发给 K8s HPA 由 K8s 控制器执行。
  3. 表结构拆分 HPA 规格与平台扩展字段，同步不覆盖平台指标配置；增加校验与幂等；循环支持 ctx 取消。
  4. 未接入真实指标前，前端应标注“仅策略演练/模拟”，或暂时隐藏自动评估。

### B8. 可观测性：日志没有采集链路，告警没有产生与评估引擎
- **位置**：`kcloude-observability/cmd/server/main.go:29-234`、`kcloude-common/mq/kafka.go`、`kcloude-common/search/es.go`、`backend/deploy/scripts/seed-es.go`
- **问题**：
  - 没有任何服务/采集器写入 `observability_logs`（只有通用 CRUD 可手动插），ES 索引/mapping 只由手工脚本 `seed-es.go` 创建；配置 `ES_URL` 后日志列表优先查 ES，空索引/索引不存在时要么返回空要么报错回退 MySQL（而 MySQL 也没数据）。
  - `alert-rules` 没有规则评估引擎，也没有任何生产者向 `kcloudde.alerts` 发消息；Kafka 消费者仅能接收外部生产者事件，且 `NewConsumer` 使用 `OffsetNewest`、无 consumer group、无 offset 持久化、启动时 Kafka 不可用则永久返回 nil、无重试/DLQ，重启丢消息、多实例重复消费。
  - `silence` 把 `silencedUntil` 写成当前时间，无到期自动恢复逻辑（UI 文案说静默 1 小时）；`test` 动作不执行表达式，只看库内 status。
  - `related-logs` 只取 `observability_logs` 最早的 500 条（`ORDER BY id ASC LIMIT 500`）再在内存匹配，告警关联日志通常找不到最新记录。
  - ES 检索：`SearchLogs` 不传排序（注释称“最新记录”但实际按 ES 默认相关度/未排序）；忽略前端 `sortField/sortOrder`；`SearchLogs` 精确 `term` 过滤依赖索引 mapping（动态 mapping 时 `level/pod` 为 text 不匹配，除非先跑 seed 脚本建 keyword mapping）；`searchDocs` 返回 `_source` 不带 `_id`；`from+size` 超过 10000 会受限；ES 无鉴权头支持。
  - `WriteAudit` 每次启动 `backfillAuditES` 全量重写所有审计日志，数据大时启动慢、请求多。
- **修复**：
  1. 明确日志链路：例如 Filebeat/Fluent Bit → Kafka → 消费者写 MySQL/ES（或服务端 Pod log collector 定时采集），服务启动时创建 index template/mapping（`level/pod/time` keyword、`msg` text、`time` 按时间字段映射），日志写入同时双写 ES；ES 不可用回退 MySQL。
  2. 实现告警规则评估器：按周期查询指标/日志，命中后生成 `alert-events`、推 Kafka、按通知渠道发送、支持静默到期与恢复；告警事件按时间倒序默认排序。
  3. Kafka 改用 consumer group + 手动/自动提交 offset，支持重连、指数退避、失败重试与死信 topic，优雅关闭。
  4. ES 搜索支持 `sortField/sortOrder`、返回 `_id`，过滤/排序字段统一 mapping，分页超过阈值使用 `search_after`/滚动；审计回填按 id 增量/分页批量执行。
  5. 相关日志查询按时间倒序+关键字/告警时间窗过滤，先查 ES 索引。

### B9. 运维/交付/运营模块基本是“改状态字段”
- **位置**：`kcloude-ops/cmd/server/main.go:31-97`、`kcloude-delivery/cmd/server/main.go:20-111`、`kcloude-operation/cmd/server/main.go:28-50`
- **问题**：
  - 备份 `run` 只更新 `lastBackup/lastResult=成功`；`restore` 只写 `lastRestore=成功`；`toggle` 只切状态。巡检 `run` 固定 `duration=12 秒`、`status=完成`，不检查任何项；`report` 拼模板字符串。没有任何调度器真的按 `schedule` 执行。
  - `backup-repository` 统计 `totalSize` 时直接取 size 字符串第一个数字，忽略单位（“512 MiB”会当 512 GiB 计入）。
  - GitOps `diff/sync/rollback`、Releases `pause/rollback` 只改状态字段，不 clone Git、不调用 ArgoCD/Helm、不部署。
  - 账单 `applyInvoice`、工单 `close` 只改字段；成本分摊无任何计量计费逻辑。
- **修复**：
  1. 备份/恢复接入 Velero 或集群快照 API；巡检实现真实检查项（节点、证书、存储、配置等）；增加定时调度（robust cron，分布式锁/单实例）。
  2. GitOps 接入 ArgoCD/Flux 或至少实现真实 git 拉取与 kustomize/helm diff；发布接入 Helm/Argo Rollouts 等。
  3. 计费接入资源用量计量（Prometheus/计量任务），发票/工单若只是演示流程需明确标注；修复 size 单位解析（Ki/Mi/Gi/Ti 换算）。
  4. 暂未接入的模块统一在前端标记“演示/未接入”并禁止产生“成功”假状态；后端对应动作返回明确未实现错误。

### B10. 系统设置大量“存了但没人用”，通知/API Token/许可证为假功能
- **位置**：`kcloude-system/cmd/server/main.go:115-137, 171-472, 474-561`、`kcloude-auth/internal/rpc/handler.go:115`、前端各页面
- **问题**：
  - `notifications/test` 不发送邮件/短信/企业微信/Webhook，只往设置里写 `test: 成功`。
  - 创建的 API Token 只是 `km_****_<8hex>` 掩码，既不返回可用明文也不被网关/任何鉴权中间件识别；无法用于开放 API。
  - 许可证仅存 JSON，任何接口/功能不校验授权到期/节点数；`licenseInfo` 的 `daysLeft` 仅在解析成功时有值。
  - 以下设置项全仓库无消费方：`sessionTimeout`（JWT TTL 硬编码 8h）、`passwordPolicy`（密码仅 6 位校验）、`autoRefresh`（前端 store 字段未使用）、`oidc/ldap/saml`（无 SSO 实现）、`mfa`（仅展示开关，无二次验证）、`auditForward*`（无审计转发代码）、`platformName`（前端品牌硬编码）、`defaultCluster`（未使用）；`security_checks` 的 `scan` 只更新 `scannedAt` 并重算状态，不执行任何检查、不新增检查项。
- **修复**：
  1. 通知渠道实现真实发送（SMTP/Webhook/企微机器人），测试接口返回真实失败/成功；渠道凭据脱敏存储。
  2. API Token 改为生成随机高熵明文、仅展示一次、数据库存哈希；在网关中间件增加 `Authorization: Bearer` 同时支持 JWT 与 API Token 校验，并绑定 scope/过期时间。
  3. 许可证实现统一校验中间件/服务（启动、登录或关键接口检查到期与限额），或明确该功能仅为演示。
  4. 让设置项真正生效（读取 `sessionTimeout` 设置签发 TTL，`autoRefresh` 驱动前端定时刷新，`platformName` 注入页面标题，`defaultCluster` 作为初始集群）；SSO/MFA 未实现前在 UI 中隐藏或标注“未实现”，不要提供可保存却无效果的开关；审计转发在审计写入链路中按设置推送 SIEM/Syslog/Webhook/Kafka。
  5. 安全扫描实现真实检查规则（Pod 安全上下文、RBAC、证书、镜像等）并初始化检查项种子；扫描后更新每项 status/finding。

---

## 四、P2 — 通用能力、数据模型与接口问题

### C1. `Resource.Search` 字段完全未被使用，关键字搜索是全表 JSON CAST LIKE
- **位置**：`kcloude-common/crud/crud.go:263`
- **问题**：所有资源都声明了 `Search` 白名单，但 `List` 实际 SQL 为 `name LIKE ? OR CAST(data AS CHAR CHARACTER SET utf8mb4) LIKE ?`，既忽略 `Search`，又会对整行 JSON 做字符集转换和全表 LIKE（无法走索引、性能差），且会命中隐藏字段（如 `passwordHash` 片段）。
- **修复**：按 `r.Search` 白名单拼接 `JSON_UNQUOTE(JSON_EXTRACT(data,'$.field')) LIKE ?`（字段名来自代码白名单，值参数化）；明确排除 `Hidden` 字段；为常用搜索/筛选/排序字段建生成列+索引或在表模型中拆出检索列；需要对 `name` 与白名单字段做 OR。

### C2. 数据库模型过于简陋，无唯一约束/索引/迁移
- **位置**：`backend/deploy/mysql/init/01_schema.sql`、`kcloude-common/crud/crud.go:136-157`、`kcloude-*/migrations/.gitkeep`
- **问题**：
  - 35 张表清一色 `id/name/data JSON/created_at/updated_at`，只有 `KEY idx_name(name)`；无任何唯一约束（集群名、用户 username、集群内 `cluster+namespace+name` 均可重复），筛选/排序字段全部在 JSON 内无索引，数据量大后列表/统计会全表扫描。
  - `AutoMigrate` 在服务启动时 `CREATE TABLE IF NOT EXISTS` 与 `gen-seed.mjs` 生成的 schema 双份维护，字段/索引演进无法同步；`migrations/` 目录全空。
  - 各服务启动只建表，不跑 seed；若 MySQL 已有空库未导入 seed，则无管理员无法登录。
- **修复**：
  1. 引入迁移工具（golang-migrate/Atlas/Flyway），每模块维护自己的 `migrations` SQL 并按版本执行；移除/仅 dev 保留 `AutoMigrate`。
  2. 为业务身份添加唯一索引：`security_users(JSON_UNQUOTE(username))`（或拆列）、`cluster_nodes(cluster,name)`、各 K8s 资源 `(cluster, namespace, name)` 唯一键，或用 K8s UID 作为外部键。
  3. 为高频筛选/排序（cluster、namespace、status、time、updated）建生成列/索引或拆列；修正分类排序字段类型（如 `capacity` 目前字符串排序）。
  4. 将表结构生成脚本与迁移合并为单一权威来源；seed 拆分为基础（必选）与 demo（可选）。

### C3. K8s 操作与数据库写入非原子，缺少补偿/幂等
- **位置**：`kcloude-workload/cmd/server/k8s.go:238-311`、`kcloude-common/crud/crud.go:370-407`、`kcloude-common/crud/actions.go`
- **问题**：Deployment 创建先 `kubectl create` 后插库；如果插库失败留下孤儿资源。删除先删 K8s 后删库；删库失败记录残留但资源已删。扩缩容/镜像/重启操作后 `a.Save` 失败同样出现 DB 与集群不一致。动作响应和缓存失效也在动作之后，没有失败状态记录。
- **修复**：引入操作任务表/状态机（Pending/Running/Succeeded/Failed），先写意图再执行，失败可重试/对账；或每次以 K8s 为准，DB 只做缓存并用唯一键 upsert；关键动作记录失败原因并允许重新同步。

### C4. Kafka 客户端实现缺陷
- **位置**：`kcloude-common/mq/kafka.go:14-151`
- **问题**：`NewConsumer` 在 Kafka 启动前不可用即永久返回 nil；使用 `OffsetNewest` 无 offset 持久化（重启丢消息）；无 consumer group（多实例重复消费、无法水平扩展）；`Notify`/错误处理不完整；`Producer.Publish` 直接写 `Input()` 可能阻塞请求路径，且 Close 后 Publish 有向已关闭 channel 发送的竞态；无重连；没有优雅关闭接入（observability 创建 consumer 后丢弃引用）。
- **修复**：使用 sarama/segmentio consumer group，持久化 offset、支持重试与 DLQ；客户端断线重连/延迟初始化；Publish 改为非阻塞带缓冲或显式错误返回；服务统一注册 Close 和 SIGTERM 处理；启动时确保 topic 存在或声明 auto-create 预期。

### C5. ES 客户端实现缺陷
- **位置**：`kcloude-common/search/es.go`
- **问题**：不创建索引/mapping/模板；`SearchLogs` 不支持排序且 `term` 过滤与动态 mapping 不匹配；`SearchLogs`/`SearchAuditLogs` 忽略 `q.SortField/SortOrder`；结果不含 `_id/_index`；没有 `track_total_hits: true`（ES 7+ total 可能被截断为 10000）；`IndexDoc` 无重试/批量；`backfillAuditES` 每次全量重写。
- **修复**：启动时创建 index template（明确 keyword/text/date 映射）；支持排序参数与 `track_total_hits`；返回 `_id`；使用 bulk 批量写入并做指数退避重试；全量回填改为按 id 增量、分页、并发受限；支持可选的 ES 认证（API Key/用户名密码）。

### C6. 缓存依赖跨模块手工失效
- **位置**：`kcloude-cluster/cmd/server/main.go:1481-1494`、`kcloude-common/cache/redis.go`
- **问题**：cluster 同步后手工 `Bump` 15 张表版本号（且漏了 `network_policies`/`storage_snapshots` 等表及未来新增表）；Redis 不可用时全部静默降级（符合设计）但缓存版本号错误被忽略；各服务分别创建多个 Redis 连接（auth、cluster、config、system、observability、crud）。
- **修复**：每个模块有自己的缓存失效封装（写自己的表就自增版本）；同步服务通过模块接口调用其失效逻辑；统一 Redis 客户端初始化与关闭；缓存 key/版本策略集中管理。

### C7. 网关总览/监控指标口径错误且不完整
- **位置**：`kcloude-gateway/cmd/server/proxy.go:193-268`、`kcloude-gateway/cmd/server/metrics.go:167-232`
- **问题**：
  - `count`/`listRows` 错误时静默返回 0/忽略，故障与真实 0 无法区分；`listRows` 固定只取 `pageSize=100`，Pod/Service/Deployment 超过 100 时统计截断（unhealthyPods、unhealthyServices、namespaceUsage 均受影响）。
  - `namespaceUsage` 把 Deployment 的 `cpu`/`mem` 字符串（`请求 / 限制`）当“已用 / 限制”计算百分比，实际是 request/limit，不是使用率；且只取前 100 条。
  - `overview` 不按前端选中的集群过滤，所有集群混在一起；`degradedDeployments` 依赖 `status=Degraded`，而同步逻辑几乎不会把故障 Deployment 标为 Degraded（见 B5）。
  - `MetricsTracker` 注释写“最近 15 分钟”，实际数组是 1440 个分钟桶；`metrics` 支持 1h/6h/24h，但 `metrics` 接口里的 `p99` 是各分钟合并样本的 p99，QPS 是历史分钟平均/60，前端按“实时”展示。
- **修复**：聚合统计下沉到各模块或专用只读服务（SQL聚合接口），支持 cluster 过滤和全量统计；区分错误（返回错误码）与 0；namespace 用量改用真实 metrics 数据；网关指标修正注释/口径或接入 Prometheus。

### C8. 审计链路不完整
- **位置**：`kcloude-gateway/cmd/server/proxy.go:155-191`
- **问题**：仅记录“成功且非 GET”的请求；失败/拒绝/登录/登出/只读 POST 动作（yaml/logs/diff/values/history/test/related-logs 等）也被当成写操作记录；动作语义只记 `METHOD path`，`detail` 固定“网关写操作”，`cluster` 取 query 参数大多为空；异步 goroutine 失败只打日志可能丢审计；无登录审计；`WriteAudit` 同步写库+Kafka 发布，DB 慢时拖慢/掉事件。
- **修复**：定义审计注解/动作元数据（资源、动作名、目标 ID、集群、结果、耗时、请求摘要），网关按路由配置采集；登录失败/成功、被拒绝授权、网关 5xx 均记录；改为可靠异步队列/本地 outbox，失败重试；过滤掉只读查询型 POST 或标记为 read 不审计；集群从资源/ body/路径解析。

### C9. 缺少测试、CI 与契约校验
- **位置**：全仓库（`find . -name '*_test.go' | wc -l` = 0）、`scripts/test-all.sh`
- **问题**：没有任何单元测试/集成测试；`scripts/test-all.sh` 实际 0 测试也输出“全部模块测试通过”；CRUD 白名单排序/筛选、认证、密码哈希、HPA、同步逻辑没有回归保护。
- **修复**：至少为公共库（crud SQL 生成、白名单校验/hidden 过滤、YAML、JWT、中间件）和各模块 handler 加 Go 单元测试（sqlmock/httptest），为关键链路加 Testcontainers 集成测试（MySQL/Redis/ES/Kafka 可选）及前端 lint/build CI；测试脚本在无测试时明确提示覆盖率。

---

## 五、P3 — 前端问题

### F1. `ServerTable` 只拉第一页 100 条，统计数字全部失真
- **位置**：`kcloude-web/src/components/ui.jsx:191-219`、使用 `ServerTable + pagination={false}/onData` 的页面（`cluster.jsx:328`、`config.jsx:70-71,325`、`delivery.jsx:170`、`operation.jsx:132-134`、`ops.jsx:138`、`security.jsx:364,428`、`storage.jsx:153`、`workloads.jsx:564-569,698-701`）
- **问题**：`ServerTable` 永远只请求 `page=1&pageSize=100`，且多数页面 `pagination={false}` 隐藏分页/总数；超过 100 行的数据看不到；`onData` 基于前 100 行计算统计（审计总数、成本汇总、发布成功率、巡检通过/失败、HPA 数量、安全评分等全部偏小）。
- **修复**：`ServerTable` 支持服务端分页/排序（复用 `DataTablePage` 或传 `fetchData`），返回并展示 `total`；统计类指标改由后端提供聚合接口或在 SQL 中计算；临时如需全量可循环 `fetchAll` 并展示加载/上限提示。

### F2. 前端“集群切换”只在内存里，不参与任何请求
- **位置**：`kcloude-web/src/layout/AppLayout.jsx:160-170`、`kcloude-web/src/store/useAppStore.js:9-10`、各列表页
- **问题**：顶部集群选择器只更新 Zustand `clusterId` 并弹成功提示；所有 `listResource`/`fetchOverview`/`fetchMetrics` 都不带 cluster 参数，页面展示仍是全量数据；`clusterId` 甚至不持久化。多处创建表单硬编码默认集群 `docker-desktop`、命名空间 `default`，与真实集群数据不匹配。
- **修复**：将 `cluster` 作为全局查询参数注入 `listResource`/`overview`/`metrics`；后端支持并强制校验用户可访问集群范围；创建表单从 `/api/cluster/clusters` 和 `/api/workload/namespaces?cluster=...` 动态加载集群/命名空间，未选择集群时给出提示。

### F3. 数据加载与参数传递细节缺陷
- **位置**：`kcloude-web/src/api/client.js:83-97`、`components/ui.jsx:322-359`
- **问题**：`DataTablePage` 传入 `signal`，但 `listResource` 没有接收并传给 `request`，取消请求无效（仅靠 requestId 丢弃过期结果）；`DataTablePage` 的筛选选项 `optionRows` 也只拉 100 条；`fetchAll` 最多 50 页 × 100 = 5000 条，超出会静默截断导出。
- **修复**：`listResource` 透传 `signal`；筛选选项改由后端提供 distinct 值接口或带搜索的远程 Select；导出改后端流式导出或明确提示上限。

### F4. 列表默认按 `id ASC`，告警/日志展示最旧数据；排序契约不一致
- **位置**：`kcloude-common/crud/crud.go:281-292`、`kcloude-web/src/pages/Dashboard.jsx:62`、`observability.jsx:240-301`
- **问题**：未传 `sortField` 时统一 `ORDER BY id ASC`；Dashboard 最近告警（`pageSize=4`）取到最早 4 条；日志中心未指定排序，显示最早日志；ES 检索路径忽略排序字段，行为与 MySQL 不一致。
- **修复**：为每个资源配置默认排序（时间/更新时间/ID 倒序），前端日志/告警默认按时间倒序；ES 路径支持 `SortField/SortOrder` 并与 MySQL 保持一致；前端列上的 `sorter` 需与后端 `Sort` 白名单逐项核对并加测试。

### F5. 前端功能契约/交互缺口
- **位置**：`kcloude-web/src/pages/*.jsx`、`components/ui.jsx`
- **问题**：
  - 部分页面缺少创建入口：发票、安全检查项、告警事件（无 Kafka 时）、日志等只能只读空表。
  - `RowActions` 的“编辑/删除/系统只读”保护只在前端隐藏，后端未对 Update/Action 做同样保护；`EditRecordModal` 用 `Object.keys(row)` 自动生成所有字段表单，会暴露内部字段并允许无约束修改（如直接编辑 users 的任意字段、clusters 的任意字段）。
  - `rowKey` 多处有冲突风险：`releases` 用 `app+cluster`（同一应用同集群多次发布冲突）、`cost-rows` 用 `tenant+cluster`、`checks` 用 `item+target`；`ServerTable` 默认回退 `name` 对日志/审计也会重复。
  - YAML 导入见 B5；`Deployments` 扩缩容初始副本取 `ready` 而非 `desired`。
  - `listResource` 未透传 `signal`（F3）；删除资源后缓存/列表通过 window 事件刷新，跨标签页无同步。
- **修复**：行 key 统一用后端 `_id`（ES 结果返回 `_id`）；编辑表单按资源定义明确字段白名单与控件类型，敏感/只读字段不可编辑；后端对所有写路径执行权限与系统命名空间保护；补齐/隐藏未实现页面的写入口。

---

## 六、P3 — 工程结构、部署与文档清理

### E1. 73 个 `doc.go` 占位文件 + 空 `internal` 分层，代码全堆在 `cmd/server/main.go`
- **位置**：12 个模块各自的 `api/doc.go` 与 `internal/{handler,model,repository,router,service}/doc.go`（共 72 个），加 `kcloude-common/k8s/doc.go`（共 73 个）；所有实现都在 `cmd/server/main.go`（cluster 1527 行、system 569 行、workload 417 行、config 370 行等）
- **问题**：README/分析文档描绘的分层架构并不存在；空包会误导后续开发，也让依赖边界无法建立；`cmd/server/main.go` 混杂路由、SQL、业务、K8s 调用、定时任务，难以测试和维护。
- **修复**：
  1. 短期：删除无用 `doc.go` 占位骨架（或只在真正分层的包中保留），先让目录反映真实结构。
  2. 中期：按模块将代码拆到 `internal/config`、`internal/model`（DTO/校验）、`internal/repository`（SQL）、`internal/service`（业务/K8s/缓存/Kafka）、`internal/handler`（HTTP）、`internal/router`，`cmd/server/main.go` 只做装配启动。
  3. 公共能力下沉 `kcloude-common`：K8s 客户端、审计、响应、验证、分页查询。

### E2. `kcloude-api` 是死骨架
- **位置**：`kcloude-api/`（`api`、`internal/*` 全为 doc.go，`internal/conf/config.go` 未被引用且 `gofmt` 不通过，无 `cmd/server`）
- **问题**：`go.work` 引入但没有任何运行时用途，仅存放 IDL/kitex_gen 与一个废弃 conf；构建时浪费资源，`conf.go` 还是全仓库唯一 gofmt 违规文件。
- **修复**：要么将其收敛为纯 IDL/生成代码模块（清理空包与 conf），要么真正作为网关/BFF 聚合入口实现；至少删除 `internal/conf/config.go` 与空目录并 gofmt。

### E3. `kcloude-operation` 缺失结构/部署文件，仓库遗留编译产物
- **位置**：`kcloude-operation/`（只有 `cmd/server/main.go`、`go.mod` 与未跟踪的 16MB Mach-O 文件 `kcloude-operation/server`；无 Dockerfile/internal/api/migrations）
- **问题**：与其他 11 个模块结构不一致，无法用统一模板构建镜像；`kcloude-operation/server` 是误生成的 macOS 可执行文件，不应提交。
- **修复**：删除 `kcloude-operation/server` 并将 `*/server`、本地二进制加入 `.gitignore`；补齐 Dockerfile/目录骨架或明确简化模块规范；检查是否还有其它误生成产物。

### E4. `backend/` 遗留空目录、过期 go.mod 与过期文档
- **位置**：`backend/common/{auth,cache,config,crud,db,mq,response,search}`（全部为空目录）、`backend/go.mod`/`go.sum`（`go build ./...` 输出 “matched no packages”，脚本带 `//go:build ignore`）、`backend/README.md`（仍写 `backend/common`、`backend/gateway`、`backend/services`、`kcloudde-web/`）、`docs/ANALYSIS_PROMPT.md`（引用已删除的 `kcloudde-web/src/mock/data.js` 与 `kcloudde-web/` 路径）、`scripts/README.md`（占位“后续阶段迁入”）
- **问题**：目录、依赖和文档均与现状不符，误导开发与部署；`backend` 仍被 `go.work` 引入。
- **修复**：删除 `backend/common` 空目录与无用 `backend/go.mod/go.sum`（或明确只保留部署/脚本并移出 go.work）；重写 README 与实际目录/端口/环境变量/启动方式一致；更新分析文档路径与现状；将 `scripts/README.md` 写清脚本用途。

### E5. 启动/部署脚本与容器镜像问题
- **位置**：`backend/scripts/run-all.sh`、`scripts/start-all.sh`、`scripts/build-all.sh`、各模块 `Dockerfile`、`deploy/`（仅模板与空 README）
- **问题**：
  - `kcloude-operation` 无 Dockerfile；其余 Dockerfile 使用 `COPY . .` 全仓库复制（构建慢、上下文大），最终镜像仅 `alpine:3.20`：缺 `kubectl`、CA 证书、时区数据，K8s Kubectl 调用无法工作；以 root 运行；无 HEALTHCHECK。
  - 两套启动脚本重复且不一致：`backend/scripts/run-all.sh` 编译到 `backend/bin`、固定 sleep、“legacy”；`scripts/start-all.sh` 依赖 `screen` 与已存在 Docker 容器、编译到 `/tmp/kcloude-bin`、`pkill -f /tmp/...` 清理可能误杀。均未做优雅关闭（SIGTERM 直接 kill）。
  - `deploy/` 几乎为空，无 K8s 清单/Helm Chart/compose 全栈编排。
- **修复**：统一一个 `Makefile`/脚本入口（构建、启动、停止、测试），引入进程管理或 docker compose 健康检查/依赖顺序；镜像多阶段构建只复制所需 go.mod/go.sum/模块源码，安装 ca-certificates（或去掉 kubectl 依赖），非 root、加 HEALTHCHECK；补全 `kcloude-operation/Dockerfile`；补充生产 compose/Helm/K8s 清单与配置说明。

### E6. 无优雅关闭、无结构化日志/健康依赖检查
- **位置**：`kcloude-common/crud/crud.go:130-133`、`kcloude-gateway/cmd/server/main.go:68-69`、`kcloude-auth/cmd/server/main.go:383-388`、`kcloude-observability/cmd/server/main.go:76-85`
- **问题**：HTTP 服务 `h.Spin()` 无 signal 处理，Kafka producer/consumer、Redis、MySQL、Kitex server 不关闭；healthz 仅返回固定字符串，DB/依赖断开后仍报 ok；日志使用标准库 `log` 无级别/结构化字段。
- **修复**：统一 main 启动封装，监听 SIGINT/SIGTERM、按序关闭 HTTP/Kafka/RPC/DB/Redis；healthz 增加 readiness（DB Ping、可选依赖状态）区分 liveness/readiness；引入 slog/zap 结构化日志与请求 ID。

---

## 七、逐页面能力现状对照表

| 页面/资源 | 同步（K8s→DB） | 真实 K8s 操作 | 现状说明 |
| --- | --- | --- | --- |
| 概览 Dashboard | 间接 | 自检为假 | 指标聚合全集群、CPU/内存/磁盘恒为 0；自检只读 DB 文本 |
| 集群管理 | 导入真实（部分） | 仅导入 | 新建集群为假；升级为假；删除不级联；kubeconfig 不保存 |
| 节点管理 | 真实 | 无 | cordon/uncordon/drain 只改 DB；扩容节点为假；CPU/内存恒 0 |
| 集群运维 | 无同步（仅升级插记录） | 无 | 备份/升级任务均为假记录 |
| Deployment | 真实 | 创建/删除/扩缩容/重启/回滚/改镜像真实（受 B1/B2 限制） | 日志是假数据；YAML 导入只解析 4 字段且 replicas 传错 |
| Pod | 真实 | 无 | 日志/终端/事件为假输出；删除/重启只改 DB |
| StatefulSet/DaemonSet | 真实 | 无 | 创建/扩缩容/重启/删除只改 DB |
| Job/CronJob | 真实 | 无 | 创建/重试/触发/暂停只改 DB |
| Helm 应用 | 未同步 | 无 | 全部 DB 假实现（values/history/upgrade/rollback/uninstall） |
| Service/Ingress | 真实 | 无 | 增删改只改 DB；TLS 检查为文本拼接；控制器为 DB 聚合 |
| NetworkPolicy | 未同步 | 无 | 仅手工 CRUD，页面始终无同步数据 |
| PVC/StorageClass | 真实 | 无 | 创建/扩容/设默认/删除只改 DB；容量按字符串排序 |
| 卷快照 | 未同步 | 无 | 创建/恢复只改 DB |
| ConfigMap/Secret | 仅元数据 | 无 | 增删改只改 DB；秘密值未存储；版本对比是假 diff |
| HPA | 真实（覆盖平台字段） | 无 | 指标是表单静态值；不驱动 K8s；每次同步清空 metrics |
| 用户/角色/租户 | 平台数据 | — | CRUD 真实但无授权、无唯一约束、密码策略缺失 |
| 审计日志 | 平台生成 | — | 仅成功写请求；ES 双写/回填；无登录/失败审计、无转发 |
| 安全检查 | 无 | 无 | 无种子；扫描只更新时间戳不执行检查 |
| 监控中心 | 无 | 无 | 网关内存指标 + 集群字段（0）；无 Prometheus |
| 告警规则/事件 | 无 | 无 | 无评估引擎/无事件生产者；Kafka 消费可选但易丢消息 |
| 日志中心 | 无 | 无 | 无日志写入/采集链路；ES 依赖手工脚本建索引 |
| 备份恢复 | 无 | 无 | 策略/执行/恢复均为 DB 假操作；仓库统计单位错误 |
| 巡检任务 | 无 | 无 | 执行/报告为假数据，无调度 |
| GitOps/发布 | 无 | 无 | 同步/差异/回滚/暂停均为改状态字段 |
| 成本账单/工单 | 无 | — | 成本无计量；发票/关单为改字段 |
| 系统设置 | — | — | 设置项 CRUD 真实；通知测试假；API Token 不可用；许可证不校验 |

---

## 八、建议修复路线图（按依赖顺序）

### 阶段 0：止血与清理（1~2 天，先做）
1. 删除/禁用假功能：前端对未实现模块的写操作禁用并标注“未接入”，后端对应接口返回 501；至少移除“假成功”的通知测试、API Token、审计转发等误导功能，或改文为“未实现”。
2. 安全止血：修复 S1-S6（RBAC 框架落地前至少先收口危险接口：用户/角色/设置/集群删除仅 admin；补齐 passwordHash 过滤与密码策略；禁用默认密钥；限制 Webhook 目标）。
3. 修复网关超时/上下文（B2）：导入改异步任务或单独超时；`runKubectl` 接收请求 ctx。
4. 清理仓库：`kcloude-operation/server` 二进制、`backend/common` 空目录、`backend/go.mod` 过期依赖、废弃 `kcloude-api` 骨架或收敛；更新过期文档；补 `.gitignore`。
5. 加上统一 recovery/超时/请求体上限/优雅关闭骨架。

### 阶段 1：打通核心 K8s 链路（3~5 天）
1. 实现 `kcloude-common/k8s`（client-go）：按集群加载 kubeconfig（加密持久化/Secret），支持 context/多集群，统一资源模型、动态 client 与 informer/watch 基础。
2. 重写同步：由各模块同步器负责本模块表（B3），按 UID/唯一键 upsert、保留平台扩展字段、diff + 事务/任务状态 + 互斥 + 缓存失效；补全 NetworkPolicy、Snapshot 等缺失同步。
3. 把 Deployment/Pod/StatefulSet/DaemonSet/Job/CronJob/Service/Ingress/ConfigMap/Secret/PVC/SC 的真实 CRUD 与动作接口换成 client-go；日志/终端/事件接真实 API（或暂时禁用）。
4. 修复 YAML 导入（服务端 apply）、集群删除级联、节点真实操作（或禁用假操作）、状态判定与真实指标（metrics-server/Prometheus，缺数据时显示 N/A）。

### 阶段 2：补全平台业务与可观测性（3~5 天）
1. 可观测性链路：日志采集/入库与 ES mapping 管理；告警规则评估引擎、Kafka 生产/消费（consumer group/offset/DLQ）；告警静默到期；相关日志查询。
2. HPA：真实指标采集 + patch K8s scale；同步不覆盖平台配置。
3. 运维/交付/运营：按实际需要接入 Velero、ArgoCD/Flux/Helm、计费计量；不做的明确下线或标示演示。
4. 系统设置生效：sessionTimeout、passwordPolicy、autoRefresh、platformName、defaultCluster；真实通知发送；可用 API Token；许可证校验；SSO/MFA 未实现先隐藏；安全扫描实现真实检查项并补种子。

### 阶段 3：数据模型与质量工程（持续）
1. 引入迁移工具，拆列/生成列/唯一索引/组合索引；统一 gen-seed；补默认排序与资源契约测试。
2. 重构各模块到 `internal/*` 分层，删除空 `doc.go`；拆分 `cmd/server/main.go`；公共 K8s/审计/查询/验证下沉 `kcloude-common`。
3. 补单元测试（crud 白名单与 hidden、JWT/中间件、密码、HPA、各模块 handler）+ 可选中间件集成测试；接入 CI（build/vet/test/lint、前端 build）。
4. Docker/K8s 部署：多阶段镜像、非 root、健康检查、完整 compose/Helm 清单；统一启动脚本；文档与现状同步。

---

## 九、验收建议（修复后至少验证）

1. `go build ./...`（所有模块）、`go vet ./...`、`npm run build` 与新增测试全绿；无 untracked 二进制/空目录。
2. 安全用例：无 token 访问任意服务 401；普通用户访问用户管理/设置/删除接口 403；禁用用户后旧 token 立即失效；PUT 用户传 `passwordHash` 无效；重复用户名被拒。
3. 多集群用例：导入两个不同 kubeconfig（含远程 context），创建/扩缩容/删除 Deployment 分别落到正确集群，重启服务后仍可操作；集群删除后关联数据消失。
4. 同步一致性：重复导入不改变无关行 `_id`、不丢失 HPA metrics；NetworkPolicy/Snapshot 可见；导入失败可回滚/重试；超过 100 条数据时列表总数/统计正确。
5. 前端用例：顶部切换集群后各列表/概览/指标只显示该集群数据；筛选下拉包含全量 distinct 值；告警/日志默认最新在前。
6. 可观测性用例：产生日志后可在日志中心检索；规则触发产生告警事件并写库/推 Kafka；Kafka 重启后不丢未消费事件；ES 关闭自动回退 MySQL 且结果一致。

---

*附：扫描产生的关键量化数据*  
- Go 模块：14 个（全仓库共 73 个 `doc.go` 占位文件），`go build ./...` 全部通过；`go vet` 仅第三方依赖警告；`gofmt -l` 仅 `kcloude-api/internal/conf/config.go`。  
- 业务表：35 张，schema 与 Go 资源注册一致；`migrations/` 12 个目录全部只有 `.gitkeep`；`*_test.go` 0 个。  
- 前端：22 个源文件，`npm run build` 通过，主 chunk 约 1.25 MB（gzip 386 KB）。  
- 真正接入 K8s 的写钩子仅 2 个（`deploymentBeforeCreate`、`deploymentBeforeDelete`）；共 15 处 `kubectl`/`exec.Command` 调用，全部位于 cluster/workload。