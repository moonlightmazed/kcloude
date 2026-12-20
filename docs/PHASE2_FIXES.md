# 阶段 2 进度记录

本次已落地：

1. **前端数据完整性与全局集群作用域**
   - `ServerTable` 改为 `fetchAll` 拉取全部页面（上限提升到 200 页×100 条），统计数字（审计/成本/发布/巡检/HPA/安全评分等）不再只基于前 100 行；`DataTablePage` 筛选下拉选项同样全量加载。
   - 集群选择持久化到 localStorage；`listResource` 自动为集群级模块附加 `cluster` 过滤参数（日志资源除外）；切换集群时广播数据刷新事件，表格/首页/监控中心自动重载。
   - 网关 `/api/overview` 与 `/api/overview/metrics` 支持 `cluster` 参数并向下传递到各服务计数与列表调用；前端首页/监控中心携带当前集群。
   - 补充 `workload/pods`、`storage/classes` 的 cluster 过滤白名单。

2. **Kafka / Elasticsearch 客户端改进**
   - Kafka 消费者改用 consumer group（组名 `kcloude-<topic>`，offset 从最早保留并自动提交），支持断线/初始化失败后自动重连，不再在启动时 Kafka 不可用即永久失效；生产者满队列时非阻塞丢弃并记录日志。
   - ES 启动时自动创建日志/审计索引 mapping（`EnsureLogsIndex` / `EnsureAuditIndex`）；搜索支持 `sortField/sortOrder`（默认按时间倒序）、`track_total_hits=true`，结果回填 `_id`；日志/审计列表接入排序参数。

3. **HPA 真实指标与扩缩容**
   - 配置服务新增 client-go 指标采集：通过 `metrics.k8s.io/v1beta1` PodMetrics 计算目标 Deployment 的 CPU/内存平均使用率（无 metrics-server 或 IO 指标时回退策略内保存值）。
   - 触发扩缩容时通过 client-go 直接更新目标 Deployment 副本数；失败则返回错误，不再出现“DB 显示已扩容、集群未变化”。

4. **开放 API Token、通知渠道与安全检查**
   - API Token 改为真实实现：生成 `km_` 高熵随机令牌，仅返回一次明文；数据库 `system_token_secrets` 仅保存 SHA-256 哈希与掩码预览；支持创建/列表/吊销/过期校验；网关识别 `km_` 令牌并调用系统服务内部校验接口，按 scope 映射权限（`*` 为管理员，含 developer 为开发者，其他只读）。
   - 通知测试：Webhook 与企业微信（机器人 Webhook）真实 POST；邮件通过环境变量 SMTP_* 真实发送；未配置 SMTP 或短信渠道返回明确 501 说明。
   - 安全检查扫描：改为读取已接入集群列表，使用 client-go 检查每个集群的 Pod 特权容器/宿主机命名空间与镜像 latest/未固定标签，写入/更新 `security_checks` 并返回真实统计；集群不可达时记录连通性失败项。
   - 前端系统设置：API Token 列表改走 `/api/system/tokens`，创建后弹窗展示一次性明文令牌；`.env.example` 与 README 补充 SMTP、SVC_CLUSTER 说明。

5. **可观测性日志管道与告警评估**
   - 新增日志 Kafka 消费（`KCLOUDE_LOG_TOPIC`，默认 `kcloudde.logs`）与内部写入接口 `POST /internal/logs`（需内部令牌）：日志写入 `observability_logs` 并异步双写 ES；ES 索引启动时自动创建。
   - 告警规则支持配置 `PROMETHEUS_URL` 后的自动评估循环（`ALERT_EVAL_INTERVAL`）：调用 Prometheus `/api/v1/query` 解析 vector/scalar 结果，条件命中时写入告警事件、更新规则状态并发布 Kafka 告警消息；规则从 Firing 恢复为 Normal；告警事件仍可由 Kafka 消费者幂等落库。
   - 告警规则“表达式测试”改为真实请求 Prometheus；“静默”改为静默 1 小时并在评估循环中尊重静默期；关联日志查询改为按最新日志倒序检索（最多 1000 条）。
   - 新增 Prometheus 查询解析单元测试；`.env.example` 与 README 补充日志 topic、PROMETHEUS_URL、ALERT_EVAL_INTERVAL。

6. **系统设置生效、许可证拦截、真实巡检与更多安全检查**
   - 系统服务新增内部接口 `/internal/settings` 与 `/internal/license`；认证服务登录时按 `sessionTimeout` 设置签发 JWT 有效期，并按 `passwordPolicy`（基础 6 位；标准/强至少 8 位且含字母和数字）校验创建/重置/修改密码。
   - 网关新增许可证过期拦截（30 秒缓存），状态为“已过期”时仅放行登录与许可证管理接口。
   - 前端读取 `platformName` 设置更新品牌名与页面标题，读取 `autoRefresh` 启用 30 秒自动刷新（首页/监控中心响应刷新事件），读取 `defaultCluster` 作为默认选中集群。
   - 巡检任务“立即执行”改为使用 client-go 对目标集群检查节点就绪、Pod 状态、Deployment 副本就绪与 PVC 绑定情况，汇总通过/警告/失败项与耗时并写入记录。
   - 安全检查新增容器 Root 用户、容器资源限制、命名空间 NetworkPolicy 覆盖检查。
   - 新增密码策略单元测试。

7. **Helm 发布同步与只读能力**
   - 新增 `kcloude-common/k8s` 的 Helm Release Secret 解码（base64 → gzip → JSON）及单元测试。
   - 集群同步新增从 `helm.sh/release.v1` Secret 提取每个发布的最新版本，写入 `workload_helm_apps`（chart/version/appVersion/status/updated），并纳入集群删除级联与缓存失效。
   - workload 的 Helm `values`/`history` 动作改为通过 client-go 读取集群内 Helm Release Secret 的真实配置与历史版本；`upgrade`/`rollback`/`uninstall` 与新建/删除明确返回暂不支持（需使用 Helm 客户端），不再伪造成功。

8. **巡检定时调度与告警通知联动**
   - 运维服务使用 cron 解析器（`github.com/robfig/cron/v3`）每 30 秒检查到期巡检任务并自动执行真实集群巡检，结果回写数据库并刷新缓存。
   - 系统服务新增 `/internal/notify`：按设置中启用的通知渠道（Webhook/企业微信/邮件）实际发送消息；可观测性告警评估产生新事件时自动推送通知。

9. **备份策略接入真实 VolumeSnapshot + 定时备份**
   - 运维 `run` 动作改为通过 client-go 对策略命名空间下所有 PVC 创建带标签的 VolumeSnapshot，统计容量、更新最近备份/结果/下次备份时间；缺 CRD 或无可备份 PVC 时返回明确错误。
   - `restore` 动作列出最近一次备份批次的 VolumeSnapshot，并通过 PVC `dataSource` 恢复为新的 PVC（不覆盖原卷），记录恢复结果。
   - `toggle` 更新启停状态与下次备份时间；新增 30 秒定时调度执行到期备份策略（失败记录 lastResult）；修复备份仓库容量统计单位换算。
   - 新增备份大小解析与标签合法性单元测试。

10. **集群级访问控制**
   - 网关基于用户 `clusters` 字段实现集群范围授权：受限用户访问 workload/network/storage/config/observability/ops/delivery/operation 及 cluster/nodes、cluster/ops 资源必须携带可访问的 `cluster` 参数，校验 query 与 JSON body 中的 cluster；cluster 列表响应按可访问集群过滤。
   - 前端写操作（创建/更新/删除/动作）统一携带当前集群参数；顶部集群下拉只显示当前用户可访问的集群并自动选择可用集群。

11. **发布单接入真实 Deployment 操作**
   - 发布单创建时要求填写镜像，后端通过 client-go 将目标 Deployment 首个容器镜像更新为新镜像并记录为“已发布/100%”。
   - 发布回滚基于 ReplicaSet 历史模板真实回滚 Deployment；暂停/继续切换 Deployment `spec.paused`；发布日志改为读取 Deployment 真实事件。
   - 前端发布单表单新增“发布镜像”必填字段。

12. **真实资源成本计量**
   - 运营服务新增 `POST /api/operation/metering/refresh` 与定时任务（`METERING_INTERVAL`，默认 5 分钟）：读取租户列表与集群列表，使用 client-go 按租户命名空间统计 Pod 容器 CPU/内存 requests（无 requests 时回退 limits）及 PVC 存储 requests，按环境单价（`PRICE_CPU_CORE_HOUR`/`PRICE_MEM_GIB_HOUR`/`PRICE_STORAGE_GIB_MONTH`）估算月度费用并幂等更新 `operation_cost_rows`，保留预算设置。
   - 前端成本账单页新增“刷新计量”按钮，`backend/.env.example` 与 README 补充计量单价与周期配置。

13. **GitOps 真实同步、差异对比与回滚**
   - GitOps `sync` 通过 git 浅克隆仓库到临时目录，读取路径下 YAML/YAML List 清单（限 200 个文件/5MB），使用 client-go discovery 解析 GVK → GVR，并通过 server-side apply（FieldManager `kcloude-gitops`，Force）应用到目标集群；记录实际提交号、上一版本、应用数量、健康状态（按 Deployment 就绪判断）与失败项。
   - `diff` 对每个清单执行 server-side dry-run apply，与集群现存对象（忽略 metadata/status）比较差异，输出 创建/更新/无差异/失败 行。
   - `rollback` 使用记录的 `previousRevision` 重新克隆并应用上一版本；失败状态仍会落库为 OutOfSync。
   - 新增 Git 仓库地址白名单校验（默认仅 http/https/ssh/git@，本地路径需 `GITOPS_ALLOW_LOCAL=1`）与路径越界校验；所有服务 Dockerfile 补齐 `ca-certificates`，delivery 镜像增加 `git`；新增 GitOps 清单解析/仓库校验单元测试。

14. **日志集群隔离、审计转发与 Pod 终端**
   - 日志资源新增 `cluster` 搜索/筛选/排序字段，ES 日志索引 mapping 补充 `cluster` keyword；移除前端与网关对日志的集群作用域豁免，日志中心按当前选定集群过滤并受用户可访问集群限制；日志页统计改用后端 `total`。
   - 审计转发设置真正生效：安全服务按 `auditForward/auditForwardType/auditForwardUrl`（30 秒缓存）异步转发新审计日志——Webhook/SIEM 走受 netguard 保护的 HTTP POST，Syslog 走 UDP，Kafka 复用既有审计 topic 发布。
   - Pod 终端改为通过 client-go `remotecommand` SPDY exec 在容器内执行只读命令（`id; hostname`，15 秒超时），返回真实输出；容器缺少 `/bin/sh` 时返回明确错误。

15. **MFA（TOTP）真实验证**
   - Thrift `LoginRequest` 新增 `otp` 字段并重新生成 Kitex 代码；网关登录接口透传 otp。
   - 用户资料新增 MFA 流程：`POST /api/security/profile/mfa/setup` 生成 TOTP 密钥与 otpauth 地址（待绑定密钥加密暂存）；`/mfa/enable` 校验 6 位动态码后启用；`/mfa/disable` 校验动态码后关闭。密钥使用 AES-GCM 加密存储并在接口响应/列表/YAML 中隐藏。
   - 登录校验：用户已绑定 MFA 时必须提供正确 TOTP 动态码；未绑定 MFA 的历史账号保持原登录方式。登录页新增可选动态验证码输入；个人中心移除直接切换 MFA 开关，改为启用/关闭 MFA 弹窗展示密钥与验证码输入。
   - 种子管理员默认 `mfa: false`（未绑定密钥时不会误要求验证码），重新生成 `02_seed.sql`。

尚未完成：SSO（OIDC/LDAP/SAML）真实流程、Helm 写操作（安装/升级/回滚/卸载）等。
