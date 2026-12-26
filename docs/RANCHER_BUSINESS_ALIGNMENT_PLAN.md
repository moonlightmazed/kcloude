# Kcloude × Rancher v2.11.0 业务对齐实施计划

## 1. 计划概述

本计划承接 `docs/RANCHER_FEATURE_GAP_ANALYSIS.md`，以 Rancher `v2.11.0` 源码为业务基准，按阶段修改 Kcloude。

### 已确认决策

| 决策项 | 结论 |
| --- | --- |
| Rancher 版本 | `v2.11.0` |
| 实施节奏 | 先 P0 分析，再分阶段实现 |
| 集群范围 | 仅导入现有集群，不实现集群创建/托管供给 |
| 认证 Provider | Rancher v2.11.0 支持的 Provider 全部覆盖 |
| 外部依赖 | 真实接入，不停留在配置项/展示开关 |
| MySQL | 允许修改表结构和迁移 |
| 租户映射 | Kcloude 租户直接映射为 Rancher Project |
| 独有功能 | 全部保留 |
| 前端 | 可大幅重构，但保持 Kcloude 风格，不模仿 Rancher UI |
| 测试环境 | 本机 OrbStack Kubernetes 集群 |

### 当前基线（P0）

- Rancher 源码已核对为 tag `v2.11.0`。
- Kcloude 当前工作树 50+ 个文件已有未提交改动，后续必须保留。
- `bash scripts/test-all.sh` 通过。
- `npm run build` 通过（仅有 bundle 体积提示）。
- 本地集群：`orbstack`，节点 `Ready`，版本 `v1.36.5+orb1`。
- 差距矩阵：101 项，详见 `docs/RANCHER_FEATURE_GAP_ANALYSIS.md`。

## 2. 总体架构原则

1. **业务语义对齐，代码实现自由**
   - 不引入 Rancher fork。
   - 继续使用 Kcloude 的 Go 微服务 + Hertz + Kitex + MySQL + React/Ant Design 架构。
   - 在 Kcloude 内部可以新增资源、服务内模块、controller 和迁移表。

2. **单一权限事实源**
   - 以 Rancher 的 User/Group/GlobalRole/RoleTemplate/Binding/Project 模型为权限事实源。
   - 网关只做认证与粗粒度路由，具体资源权限必须在服务内根据完整 RBAC 计算。
   - 下游 Kubernetes 操作用户权限必须体现为 K8s RBAC 或 impersonation，禁止所有用户共用平台管理员 kubeconfig 绕过下游 RBAC。

3. **真实资源优先**
   - K8s 状态和资源操作以 Kubernetes API/CRD 为准。
   - MySQL 保存平台元数据、绑定关系、任务、设置、审计等，不用 MySQL 伪造 K8s 状态。
   - 未实现、依赖缺失、无权限、集群不可达必须返回明确错误。

4. **项目/租户边界**
   - 所有 cluster-scoped 资源都归属于一个 Project/Namespace 或 cluster scope。
   - Project 成员权限在 Project 下统一计算，禁止通过模块自定义接口绕过。

5. **保留独有功能并分层**
   - MFA、License、成本账单、工单、巡检、发布管理、卷快照备份等保留。
   - Rancher 对齐能力与 Kcloude 独有能力在文档、路由、菜单上可区分。

## 3. 分阶段总览

| 阶段 | 目标 | 主要产出 | 进入条件 |
| --- | --- | --- | --- |
| P0 | 差距分析 | `RANCHER_FEATURE_GAP_ANALYSIS.md`、本计划、待确认项 | 已完成 |
| P1 | 认证、RBAC、租户/Project/Namespace/Quota | 可运行权限模型、认证 Provider、Project 页面 | P0 确认；租户多集群映射确认 |
| P2 | 导入现有集群、Agent、成员、kubeconfig | Rancher 等价导入流程与集群管理 | P1 基础 RBAC/Project 可用 |
| P3 | K8s 资源面完整化 | Workload/Network/Storage/Config 完整闭环、watch/informer、Project 资源 | P1/P2 可用 |
| P4 | Helm/Catalog/Fleet 与 Kcloude 交付并存 | 真实 Helm 生命周期、Catalog、Fleet 同步 | P2/P3 可用 |
| P5 | Monitoring/Alertmanager/Logging/Events | 监控告警日志真实链路 | P1/P2 可用；依赖组件就绪 |
| P6 | Velero/CIS/PSA/运维安全 | 备份恢复、CIS、PSA、Kcloude 巡检/卷备份整合 | P1/P3 可用；依赖组件就绪 |
| P7 | 系统设置/Feature Flags/审计/Support Bundle/收尾 | 设置全部生效、清理假成功与占位、文档测试 | P1-P6 主要功能完成 |

## 4. P1：认证、RBAC、租户/Project 核心

### 4.0 当前实施进度（2026-12-24）

已完成并在本地 OrbStack 验证：

1. **RBAC 模型**
   - 已实现 RoleTemplate、GlobalRole、GlobalRoleBinding、CRTB、PRTB 资源与 API。
   - 已内置 Rancher 核心角色：`cluster-owner`、`cluster-member`、`cluster-admin`、`project-owner`、`project-member`、`read-only`，以及平台管理类全局角色。
   - 网关授权已改为调用安全服务 `/internal/rbac/authorize`，按 Global/Cluster/Project 角色计算。
   - 用户创建/更新会同步兼容绑定；用户删除会清理全局、集群、项目和组成员数据。
2. **下游 Kubernetes RBAC**
   - CRTB/PRTB 创建后会同步到导入集群：CRTB 创建 ClusterRoleBinding，PRTB 在项目命名空间创建 RoleBinding。
   - 用户、用户组均可作为下游 Kubernetes subject。
   - Workload/Network/Storage/Config/Delivery 等业务模块使用用户/组身份执行下游 Kubernetes impersonation；Pod/Deployment/Job 日志、Pod 事件与发布事件读取均按调用者身份执行。
   - 节点 cordon/uncordon/drain 使用调用者身份执行下游 Kubernetes impersonation；`nodes-manage` 自动维护 `kcloude-nodes-manage` ClusterRole（节点更新、Pod 读取与 eviction 创建），`nodes-view` 自动维护只读的 `kcloude-nodes-view` ClusterRole。
   - 服务重启后会周期性 reconcile 已有 CRTB/PRTB/Quota，处理中断或旧版本遗留资源。
3. **Project/Namespace/Quota**
   - 多集群租户会按绑定集群物化 `security_projects`。
   - 每个导入集群自动创建 Rancher 兼容的 `Default` / `System` 内置 Project，内置 Project 禁止删除。
   - `default` Namespace 在未显式归属时自动进入 Default Project；Rancher v2.11.0 默认系统 Namespace 列表（支持系统设置 `systemNamespaces` 覆盖）自动进入 System Project，显式归属不会被覆盖。
   - 创建者/租户 owner 自动获得 `project-owner` 绑定。
   - Namespace 可绑定到 Project，并写入 Rancher 兼容 `field.cattle.io/projectId` 标签/注解；新建绑定会立即同步已有 PRTB 的下游 RoleBinding。
   - 支持 Namespace 移动到其他 Project 或解除归属：校验源 Project 更新权限与目标 Project 访问权限；目标 Project 已设置总 ResourceQuota 时拒绝移入；移动时清理旧 Project RBAC/配额并同步新 Project RBAC/配额，解除归属不删除业务 Namespace。
   - Project 持久化 Rancher 风格 `conditions`：Default/System Project 记录 `DefaultNamespacesAssigned` / `SystemNamespacesAssigned`，创建者 Project 记录 `CreatorMadeOwner` / `InitialRolesPopulated`，包含状态、原因、消息及状态跃迁时间；前端 Project 列表展示条件。
   - Namespace 归属与解除归属对 Kubernetes ResourceVersion 冲突使用客户端重试，避免并发更新直接失败。
   - Namespace 移动/解除归属的数据库配额清理与绑定变更在同一事务中提交；Kubernetes 切换后若 RBAC/配额清理或 DB 提交失败，立即回滚源 Project 标签、RoleBinding 和配额。相同目标重复调用会主动修复目标标签、RBAC 与配额。
   - Project reconcile 会以数据库绑定为准修复 Namespace 的 Project 标签/注解、PRTB RoleBinding 和配额，但不会自动重建已被删除的 Namespace；发现并发修改时恢复数据库中的最新归属并返回可重试错误。
   - 删除导入集群时先执行安全模块专用清理钩子：清理 Project/Namespace/Quota/CRTB/PRTB/检查项，移除下游 Namespace Project 标签与 RoleBinding/ClusterRoleBinding/ResourceQuota，并把已删除集群从租户显式集群绑定中移除；通用表清理在自定义钩子之后执行。
   - 集群服务清理多个业务模块时不再遇到首个失败即中止，会继续清理其余模块并返回可重试的聚合错误，避免半清理后无法通过重试收口。
   - Project ResourceQuota 保存 `limit/usedLimit`，并支持 Project 默认 Namespace Quota 与 ContainerDefaultResourceLimit 下发。
   - Namespace 显式配额或默认配额会创建真实 Kubernetes ResourceQuota 并写入 `field.cattle.io/resourceQuota` 注解；容器默认 limit/request 会创建真实 LimitRange。
   - 显式 Namespace 配额优先于 Project 默认配额；创建/更新前会校验 Project 总配额。
   - Project Quota 写入顺序调整为先完成 MySQL 校验与写入，再执行 Kubernetes/Project 元数据副作用；删除时先完成 DB 删除再清理下游，避免 CRUD 失败留下假配额。reconcile 会从 DB 配额行重建 Project 的 `resourceQuota`、默认 Namespace 配额和容器默认 LimitRange 元数据。
   - 旧版“平均拆分 Project 配额”的中间实现会在 reconcile 时清理。
4. **认证 Provider**
   - 已实现 Rancher v2.11.0 的 15 个 Provider 目录与 `security_auth_configs` CRUD。
   - OAuth2/OIDC/GitHub/Google/Azure AD 完成授权码、state/nonce、ID Token JWKS 验证和用户/组同步。
   - LDAP/OpenLDAP/FreeIPA/AD 完成 StartTLS/TLS、Bind、用户搜索、组成员搜索和登录。
   - SAML 五个 Provider 完成 Metadata、SP key/cert、AuthnRequest、ACS 断言校验；当前仅 SP-initiated。
   - Provider 密钥 AES-GCM 加密存储，列表响应脱敏。
   - 支持 LDAP/AD、OAuth2/OIDC 外部用户组手工刷新与周期刷新，支持 Principal 搜索接口；OAuth/OIDC 登录时加密保存 access token。
   - 支持认证 Provider 会话注销接口，注销后旧 JWT 立即失效；五个 SAML Provider 支持 `logoutAllEnabled` / `logoutAllForced`、SP 发起 IdP SLO LogoutRequest、GET/POST 签名 LogoutResponse 校验、一次性 RelayState 防重放与安全最终回跳；前端外部登录用户注销时会优先跳转 IdP SLO。
   - OAuth2/OIDC/LDAP Provider 按 Rancher v2.11.0 语义注销全部平台会话并清除 Provider access token，不伪造不存在的外部 IdP 注销端。
5. **前端**
   - 新增 Kcloude 风格的 Provider、RoleTemplate、GlobalRole、全局/集群/项目绑定、Project、Project Namespace、Project Quota 页面。
   - 登录页支持外部 OAuth/OIDC/LDAP 入口。
6. **验证**
   - 全部 Go 模块测试通过。
   - `kcloude-web` 生产构建通过。
   - 本地 OrbStack 已验证：CRTB 生成 `ClusterRoleBinding`，PRTB 在每个 Project Namespace 生成 `RoleBinding`，Namespace Quota 与 Project `usedLimit` 更新，Project 总配额超限时拒绝，普通用户和外部组用户的下游 Kubernetes impersonation 生效。
   - 本地 OrbStack 已验证：未绑定用户调用节点 cordon 被 Kubernetes 拒绝；`nodes-manage` 用户可完成 cordon/uncordon；`nodes-view` 用户只有节点只读权限；管理员与后台任务保留服务端身份。
   - 本地 OrbStack 已验证：未绑定用户读取 Pod 日志和事件均被 Kubernetes 拒绝；拥有下游 `view` 权限的成员可读取日志与事件。
   - 本地 OrbStack 已验证：导入集群后 Default/System Project 与 4 个内置 Namespace 自动归属一致；无源项目或目标项目权限时移动被拒绝；目标 Project 有总配额时拒绝移入；管理员移动后 MySQL、Namespace 标签注解及 RoleBinding 同步一致；解除归属仅移除 Project 标记且保留 Namespace。
   - 本地 mock SAML IdP 已验证：Kcloude 生成 IdP SLO 跳转并吊销平台会话；IdP 签名 LogoutResponse 校验后回跳 `/login`；RelayState 重放被拒绝；强制 SLO 时普通注销被拦截；非 SAML Provider 仅注销平台会话并清除 Provider token。
   - 本地 OrbStack 已验证：Default/System Project 自动归属后持久化对应条件；创建者 Project 持久化 `CreatorMadeOwner` 与 `InitialRolesPopulated`，API 与前端可读取展示。
   - 本地 OrbStack 已验证：删除集群清理钩子同时清除平台 Project/Namespace 绑定/Quota/CRTB/PRTB 与下游标签、RoleBinding、ClusterRoleBinding、ResourceQuota；Namespace 本身保留，租户集群列表移除已删除集群。
   - 本地 OrbStack + MySQL 故障触发器已验证：Namespace 移动和解除归属在 DB 提交失败时自动回滚源标签、RoleBinding 与 ResourceQuota；相同目标重试可修复人为漂移；服务重启 reconcile 可修复标签/RBAC 漂移。
   - 本地 OrbStack + MySQL 故障触发器已验证：Project Quota 创建、更新、删除在 DB 失败时不会产生假 Kubernetes 配额；手动移除 Project 配额元数据及下游默认配额后，重启 reconcile 可从 DB 配额行完整恢复。
   - 本地测试 IdP 已覆盖全部 15 个 Provider 的真实路由端到端流程：local 密码登录；GitHub/Google/Azure OAuth2 回调与组刷新；OIDC/Keycloak OIDC/Generic OIDC discovery、ID Token/JWKS/nonce 校验与组刷新；AD/OpenLDAP/FreeIPA Bind/Search、登录与组刷新；Ping/ADFS/Keycloak/Okta/Shibboleth SAML AuthnRequest、签名 Assertion ACS 登录、组同步与 SLO 跳转。

P1 剩余项：

- 无阻塞项；Rancher v2.11.0 对齐的 P1 核心功能与验收已完成，下一阶段进入 P2 集群导入/Agent/成员/kubeconfig。

### 4.1 目标

把 Kcloude 当前的“用户名 + 角色名字符串 + 集群白名单”模型升级为 Rancher 等价的认证与授权模型，并完成租户到 Project、Namespace、Quota 的核心落地。

### 4.2 工作拆分

#### P1-A 认证 Provider 与用户身份

- 设计 `auth_configs`、`principals`、`groups`、`group_members`、`user_attributes` 等表。
- 实现 Provider 统一接口：
  - 配置 schema、校验、加密保存、脱敏读取；
  - 登录入口/回调/登出/测试连接；
  - 用户与组 principal 同步/刷新；
  - 启用/停用约束（至少一个可用 Provider、不能锁定管理员）。
- 实现全部 Rancher v2.11.0 Provider：
  - local
  - github
  - googleoauth
  - azureAD/Entra ID
  - activeDirectory
  - openLdap
  - freeIpa
  - ping
  - adfs
  - keycloak (SAML)
  - okta
  - shibboleth
  - oidc
  - keycloakoidc
  - genericoidc
- 保留 Kcloude 的密码策略、登录限流、MFA、tokenVersion 机制，并适配新的用户/principal 模型。

#### P1-B Rancher RBAC 模型

- RoleTemplate：context、rules、inherited、builtin、locked、displayName。
- 内置角色对齐 Rancher v2.11.0 的 `role_data.go`：
  - `cluster-owner`、`cluster-member`
  - `project-owner`、`project-member`、`read-only`
  - Global Admin 及默认 GlobalRole。
- GlobalRole / GlobalRoleBinding。
- ClusterRoleTemplateBinding（CRTB）。
- ProjectRoleTemplateBinding（PRTB）。
- 绑定主体支持用户 principal、组 principal、后续 Fleet 权限主体。
- 编写权限计算与测试矩阵，覆盖 Rancher 的重要继承和越权场景。

#### P1-C 下游 K8s RBAC 与 impersonation

- 导入集群后为 Rancher 角色补充/同步对应的 Kubernetes ClusterRole/RoleBinding（根据实际权限模型）。
- Kcloude 对下游 K8s 的读写操作使用用户身份或 impersonation：
  - 禁止平台后台对所有用户统一用管理员凭据执行写操作。
  - 内部 controller 任务可以使用系统身份，但必须限定动作范围和审计。
- 对 workspace/system namespace 操作执行 Rancher 等价保护。
- 验证越权用户不能通过 API、YAML apply、GitOps、Helm values 等绕过 RBAC。

#### P1-D Project、Namespace 与配额

- 以 Kcloude 租户核心字段扩展/迁移为 Project：
  - 逻辑 Project 标识使用租户 code；
  - Project 属于 cluster（多集群租户的物化方式见待确认项）；
  - 展示名称/描述、conditions、创建者、默认项目、系统项目。
- Namespace 归属 Project：
  - 真实 K8s Namespace 创建/删除；
  - 创建时自动归属 Project 并加 Rancher 等价标签；
  - 移动 namespace 前检查权限、配额、资源冲突；
  - 删除/清理 Project 时处理命名空间归属。
- Project ResourceQuota、Namespace Default ResourceQuota、ContainerDefaultResourceLimit：
  - 落成真实 K8s ResourceQuota/LimitRange；
  - 回写 used/limit、条件与失败原因；
  - 在资源创建前做配额前置校验。
- Project 成员/Project 角色页面与 CRTB/PRTB 联动。

### 4.3 数据与迁移

- 新增迁移脚本而非只依赖 `CREATE TABLE IF NOT EXISTS`：
  - `security_tenants` 平滑升级为 Project 数据；
  - 为用户保留原角色兼容映射（例如 `platform-admin` → global admin），避免已有 admin 登录失效；
  - 不删除 Kcloude 原有 MFA、密码策略、用户资料字段。
- 迁移必须幂等、可回滚或可恢复，并在空库与已有库两种场景验证。

### 4.4 前端

- 新 Kcloude 风格页面：
  - 用户/组/用户属性/Provider 配置；
  - Global Roles、Role Templates、Global/Cluster/Project 成员绑定；
  - Projects、Project 成员、Namespaces、Quota；
  - 按权限隐藏/禁用操作，错误信息明确（不能只隐藏按钮）。
- 保持现有菜单结构可调整，不复制 Rancher UI。

### 4.5 依赖

- 认证 Provider 测试 IdP/mock（见 P0 待确认项）。
- 已导入的本地 OrbStack 集群（用于 impersonation/RBAC 验证）。
- MySQL、Redis（用于会话/缓存失效）、Kafka（审计可选）。

### 4.6 验收

1. 管理员可以创建/启用/禁用 Provider，错误配置和不可达有明确错误。
2. 每个 Provider 至少通过协议级单元/集成测试；有真实 IdP 的 Provider 完成真实登录测试。
3. 全局管理员、集群 Owner/Member、Project Owner/Member/Read-only 的权限边界通过测试。
4. 组 principal 绑定生效，成员变动后权限按 Rancher 语义刷新。
5. 受限用户不能越权读取/修改/删除资源，不能通过 Kcloude API 绕过下游 K8s RBAC。
6. Kcloude 租户与 Project/Namespace/Quota 关系真实落地；配额在集群内生效。
7. MFA、密码策略、登录限流和 Kcloude 管理员保护仍然正常。
8. 回归：`make test`、`kcloude-web` build 通过。

## 5. P2：导入现有集群与集群管理

### 5.0 当前实施进度（2026-12-25）

P2 已按已确认的单活 Agent、平台代理 kubeconfig、一次性注册 Token 与单集群绑定方案完成实现，并通过本地 OrbStack + 临时 MySQL 端到端验证：

1. **集群导入与注册生命周期**
   - 新增稳定不可变 `clusterId`（`c-` + 16 位十六进制）及 `cluster_clusters.cluster_id` 唯一索引，启动时幂等回填旧集群。
   - 新增 `POST /api/cluster/import`、`POST /api/cluster/clusters/:id/resetRegistration`、`POST /v1/agent/register`、`GET /v1/import/{clusterId}/{token}.yaml` 与 `GET /v1/agent/connect`。
   - `cluster_registration_tokens` 只保存 SHA-256 哈希；默认 TTL 1 小时、允许 1 分钟–7 天；注册时事务内一次性消费并换取 `ka_` 长期凭据，集群记录同样只保存凭据哈希。
   - 首次注册/连接自动创建 `cluster-owner` CRTB；重置注册会立即吊销长期凭据、断开当前 Agent 隧道并生成新 manifest。
   - manifest 部署 `kcloude-system` 下 Namespace、ServiceAccount、高权限 ClusterRoleBinding、身份 Secret 和单副本 Agent Deployment；生产强制 `wss://`，公开下载设置 `Cache-Control: no-store` 且不记录 Token。
2. **轻量 Go Agent、WebSocket + yamux 隧道**
   - 新增 `kcloude-agent` 模块与 Dockerfile；Agent 使用集群内 ServiceAccount 身份，支持一次性 Token 交换并将长期凭据持久化回身份 Secret（移除一次性 Token）。
   - 出站 WebSocket 上承载 yamux 多路复用，支持并发请求、流式响应和客户端取消；重连退避实测为 2s → 5s → 15s → 30s。
   - 心跳周期 15 秒、45 秒无心跳标记断开；最新合法连接替换旧连接；Agent 重启与集群服务重启后会自动重连并触发全量同步。
   - Agent 运行 nodes/workload/network/config/storage/HPA SharedInformer，事件按集群约 2 秒 debounce 触发同步，watch error 每分钟节流；保留 5 分钟轮询补偿，离线集群跳过定时同步避免错误风暴。
   - Agent 上报 Agent 版本、Kubernetes 版本、节点数与能力；集群持久化 `Ready`、`AgentConnected` 等条件与心跳时间。
3. **统一 Kubernetes 代理与下游 RBAC**
   - 共享 `kcloude-common/k8s` 客户端改为调用集群服务内部代理，不再每次拉取明文 kubeconfig；代理按集群模式选择 Agent 隧道或加密保存的静态 kubeconfig，并透传 Kubernetes impersonation。
   - CRTB/PRTB 创建先持久化绑定意图，下游不可达时状态记为 `Pending`，由分钟级 reconcile 在 Agent 恢复后补齐为 `Active`；删除时若下游不可达，会把清理意图持久化到 `security_rbac_cleanup_tasks`（PRTB 同时记录删除时的 Namespace 集合），由 reconcile 幂等补删下游 RBAC 后再清除任务；OrbStack 已验证离线成员 Pending → 恢复后生成下游 ClusterRoleBinding。
4. **用户 kubeconfig、集群代理与 kubectl Shell**
   - `system_token_secrets` 扩展 `kind=api|kubeconfig`；kubeconfig Token 绑定真实用户与单个 `clusterId`、哈希存储、默认 30 天/最长 90 天、不支持永不过期。
   - `POST /api/cluster/clusters/:id/generateKubeconfig` 生成平台代理 kubeconfig（`${PUBLIC_URL}/k8s/clusters/{clusterId}`），`revokeKubeconfig` 吊销后立即返回 401；列表仅展示脱敏预览，普通用户只能查看/吊销自己的 Token，平台管理员可管理全部 Token。
   - `ANY /k8s/clusters/{clusterId}/*` 在网关校验 kubeconfig Token、实时解析用户状态与 CRTB/PRTB，再剥离客户端伪造的 `Impersonate-*` 并重新注入可信身份；集群服务通过隧道或静态 kubeconfig 访问下游 K8s，支持 logs、exec、attach、port-forward 等流式/升级请求。
   - `POST /api/cluster/clusters/:id/shellTicket` 签发 60 秒一次性 ticket；浏览器连接 `wss://.../v1/cluster-shell?ticket=...`，Agent 仅执行 `kubectl` 参数形式，拒绝 shell 操作符、命令替换、任意可执行文件及 `--as/--kubeconfig` 等身份覆盖参数。
5. **节点、升级与删除**
   - 节点新增 labels/annotations/taints 元数据动作，修改真实 Kubernetes Node；drain 支持 `ignoreDaemonSets`、`deleteEmptyDirData`、`force`、`timeoutSeconds`，处理 PDB 429/冲突退避并返回 `blockedReasons`。
   - Agent 模式支持通过隧道滚动升级 `kcloude-system/kcloude-agent` Deployment 镜像。
   - K3s/RKE2 支持生成 Rancher 兼容 `upgrade.cattle.io/v1` master/worker Plan 并维护 Rolling/Completed/Failed 状态；未安装 system-upgrade-controller 时明确拒绝；OrbStack 返回明确的“不支持受控升级”边界。
   - Agent 模式删除集群时重试 3 次清理下游模块、撤销注册/kubeconfig Token、删除 `kcloude-system` Namespace 与 Agent ClusterRoleBinding，失败不阻断平台数据清理并在 `cluster_ops` 记录告警；kubeconfig 兼容模式保留严格清理语义。
6. **Kcloude 风格前端**
   - 集群页以 Agent 注册为默认推荐导入流程，kubeconfig 作为次级兼容入口；生成 Token/manifest 后一次性展示并提供复制、下载。
   - 新增集群详情抽屉：条件、Agent 心跳/版本、成员 CRTB、kubeconfig Token 生成/吊销、重置注册、Agent 升级、Kubernetes 升级、kubectl Shell。
   - 节点页新增标签/注解/污点编辑与 drain 参数表单；整体保持现有 Ant Design Kcloude 视觉风格，不复制 Rancher UI。
7. **本地 OrbStack 验证结果**
   - Agent manifest 部署后自动注册、Secret 轮换为长期凭据并连接 Ready；首次同步节点/Pod/工作负载数据与 `kubectl` 一致。
   - `kubectl` 创建/删除 Deployment 后约 2 秒内触发同步更新平台数据。
   - Agent 停止/重启、Agent 镜像滚动升级、集群服务重启均自动恢复 Connected + Success。
   - 注册 Token 重放、过期、重置、重新注册全部按预期拒绝/恢复；重置后旧 Agent 连接被立即断开并持续 401。
   - 用户 kubeconfig 实测：集群 Member 可读不可写；Project Member 仅可访问所属 Project Namespace，Project 外 Namespace 被下游 Kubernetes 拒绝；吊销后立即 401；kubectl logs/exec 经代理和 Agent 隧道真实可用。
   - kubectl Shell 实测可执行 `kubectl get nodes -o name`，`sh -c id` 被明确拒绝，ticket 二次复用返回 401。
   - 节点标签/注解/污点真实写入并可由 kubectl 观察；OrbStack 受控 Kubernetes 升级返回明确不支持。
   - 删除集群后平台集群/注册 Token/CRTB/Project/Namespace 绑定全部清理，kubeconfig Token 全量 Revoked；Agent Namespace 已删除，其他未启动模块的清理失败被记录为警告而未阻断删除。

已知边界：

- 本地 HTTP 网关下现代 kubectl 不会向明文 HTTP 发送 Bearer Token，因此端到端验证使用临时 HTTPS 终止代理并配置 `KCLOUDE_KUBECONFIG_CA_FILE`；生产环境必须配置 HTTPS `PUBLIC_URL` 与 `wss://` Agent 地址。
- P2 隧道为确认后的单活集群服务模型，不包含多实例 peer routing；集群服务多活留待后续高可用设计。
- K3s/RKE2 升级 Plan 结构通过单元测试验证；当前本地 OrbStack 不属于受支持发行版，真实 K3s/RKE2 升级需在对应测试集群执行。

### 5.1 目标

将“kubeconfig 直连同步”升级为与 Rancher 等价的现有集群导入生命周期；保留 kubeconfig 兼容入口，但不能再把它当作唯一导入流程。

### 5.2 工作内容

- 集群导入注册流程：
  - 创建导入集群记录（状态、描述、标签、权限）。
  - 生成有 TTL 的 Registration Token。
  - 生成集群注册命令/manifest（Kcloude 自有 Agent 或等价代理）。
  - Agent 注册、心跳、断线重连、版本/能力上报。
  - 导入超时、Token 过期/重置、重复注册保护。
- Cluster Agent 生命周期：
  - 集群 Agent 状态/条件（Ready、Agent、Connected 等）；
  - 断开/重连；
  - Agent 升级/重启或明确的降级策略；
  - 删除集群时清理 Agent/系统命名空间并回传结果。
- 集群管理：
  - Cluster 列表/详情/条件/组件状态/容量；
  - 集群成员 CRTB；
  - 按用户/角色生成 kubeconfig；
  - 集群 API 代理、kubectl shell（受 RBAC 限制）；
  - 导入集群版本/Agent 升级支持边界与状态机；
  - 节点同步、节点条件、容量、taint/label/annotation；
  - 保留并完善已有 cordon/uncordon/drain 的真实 K8s 操作与审计。
- 数据同步：
  - 引入 watch/informer 或等价事件流，减少定时轮询；
  - 断线时的同步补偿/全量对齐；
  - 集群删除时各模块内部清理接口保持幂等。

### 5.3 验收

1. 在本地 OrbStack 集群按 Rancher 等价流程完成导入（注册 Token → 部署 Agent → Ready）。
2. 集群断开/重连、Agent 重启、Token 过期/重置、重复导入均有明确状态与错误。
3. 集群成员与 CRTB 生效；用户 kubeconfig 范围受权限限制。
4. 节点列表、状态和 cordon/uncordon/drain 真实写入 K8s；无权用户看到 403。
5. 集群删除后，Kcloude 模块表和 Agent 系统资源按设计清理，无残留假记录。

## 6. P3：Kubernetes 资源面完整化

### 6.0 当前实施进度（进行中）

已完成的基础能力：

- 通用 Kubernetes 动态资源 API：Discovery、OpenAPI v3、通用列表/详情/创建/更新/Patch/删除、多文档 YAML Apply、server-side dry-run、Diff、events.k8s.io 事件查询。
- Secret 列表/详情/Diff 自动脱敏；系统 Namespace、平台高风险资源写入保护；通用写入审计。
- Agent 资源事件传播、集群事件 Hub、60 秒一次性事件 ticket 和 WebSocket 实时刷新。
- 通用 RBAC 映射：动态资源名参与平台授权，Cluster Owner/Admin 与 Project Owner 支持自定义资源，下游仍以 impersonation/K8s RBAC 为最终边界。
- Project NetworkPolicy：普通 Project 的 `np-default` 与 System Project 的 `np-default-allow-all`，支持 Namespace 创建/解绑及 reconcile。
- Pod 交互终端：一次性 ticket、SPDY exec、WebSocket 输入输出和前端终端弹窗；Pod 日志支持 container/tailLines/timestamps/previous/sinceSeconds。
- Network IngressController 发现改为读取真实 IngressClass、Ingress status 和 LoadBalancer Service。
- HPA 写入同步创建/更新原生 `autoscaling/v2` HorizontalPodAutoscaler；Kcloude 评估保留为显式增强动作。
- 新增 Project 凭据 API/页面：ServiceAccount + TokenRequest、TLS Certificate、Registry Credential、BasicAuth、SSHAuth；Secret 值只写/脱敏，Certificate 解析 CN/issuer/SAN/有效期，SSH 计算 SHA256 指纹。
- 新增 Kcloude 风格“Kubernetes 资源”页面：资源发现、筛选、编辑/Apply/Diff、事件、删除、实时刷新。
- 新增通用 typed live-resource 框架：不落 MySQL，统一使用 Kubernetes dynamic client、当前用户 impersonation、K8s 错误码映射、系统 Namespace 保护和成功写入审计；JSON 解码保留 `int64`，可被 client-go 真实写回集群。
- 新增 ReplicaSet、PersistentVolume、VolumeSnapshotClass、PodDisruptionBudget、LimitRange、ResourceQuota 的独立 typed API/摘要与 Kcloude 风格页面，并接入 Agent informer 与集群事件 WebSocket 实时刷新。
- Project 托管 ResourceQuota/LimitRange 在 typed API、通用 Kubernetes 资源 API、通用 YAML Apply、workload YAML 入口统一拦截；用户自定义策略仍可正常 CRUD。
- RBAC 补齐 typed 资源别名与 Project Member/Read-only 对 PV、StorageClass、LimitRange、ResourceQuota 的 Rancher 只读语义；写入仍以 downstream Kubernetes RBAC 为最终边界。
- Workload 共享 PodTemplate 应用器已接入 Deployment、StatefulSet、DaemonSet、Job、CronJob：支持容器名/镜像拉取策略/命令与 args、CPU/内存 requests/limits、环境变量、端口、探针、ServiceAccount、nodeSelector、tolerations、affinity、volumes/volumeMounts、imagePullSecrets、Pod/Container SecurityContext、PriorityClass 与 terminationGracePeriodSeconds；更新时只修改显式传入字段。
- 前端工作负载创建表单和 Deployment/StatefulSet/DaemonSet/CronJob“编辑配置”弹窗会从真实 Kubernetes PodTemplate 回填高级字段；编辑空值语义为显式清除，未展示字段保持不动。
- Workload 控制器级结构化能力补齐：initContainers；Deployment strategy/maxUnavailable/maxSurge/minReadySeconds/progressDeadlineSeconds/revisionHistoryLimit；StatefulSet podManagementPolicy/updateStrategy/partition/maxUnavailable/revisionHistoryLimit/多 `volumeClaimTemplates`；DaemonSet updateStrategy/maxUnavailable/maxSurge/minReadySeconds/revisionHistoryLimit；Job completions/parallelism/backoffLimit/activeDeadlineSeconds/ttlSecondsAfterFinished；CronJob concurrencyPolicy/startingDeadlineSeconds/history limits/timeZone/suspend 及 Job 模板策略。
- NetworkPolicy 专属编辑弹窗支持完整 Kubernetes Ingress/Egress JSON 规则（pod/namespace selector、ipBlock、ports/endPort）、Pod matchLabels 与策略方向；创建和更新在空规则造成默认拒绝时都要求明确确认。
- Service 完整结构化配置：`portSpecs` 支持 name/protocol/port/targetPort/nodePort/appProtocol；支持 external/internalTrafficPolicy、sessionAffinity 与 timeout、externalIPs、LoadBalancer source ranges/class、allocateLoadBalancerNodePorts、publishNotReadyAddresses、IP families/policy；Headless 转换与 ClusterIP 不可变约束由后端校验，Kubernetes 为最终边界。
- Ingress 完整结构化配置：rules 支持多域名/多路径/多后端与命名端口，tlsSpec 支持多证书，defaultBackend 支持自定义默认后端；专属弹窗从真实 K8s 对象回填，不再限制为单域名根路径单后端。
- ConfigMap 支持 `data`、Base64 `binaryData` 与 `immutable`，创建/编辑/列表/集群同步和 data 动作均返回对应信息；immutable 后禁止修改 data/binaryData 或改回 false；修复 ConfigMap/Secret 显式读取动作被 `Hidden` 过滤二次删除的问题。
- Secret 支持 `immutable` 创建/编辑/列表同步，immutable 后禁止修改 data/stringData 或解锁；values 动作返回真实明文、type 与 immutable。新增 `references` 动作，按真实 Kubernetes Pods、Deployment、StatefulSet、DaemonSet、Job、CronJob、ServiceAccount、Ingress 扫描 Secret 引用。
- Project 凭据列表展示 immutable；Certificate、Registry、BasicAuth、SSHAuth 增加“轮换”弹窗，通过 PUT 更新真实 Kubernetes Secret，immutable 凭据在前后端均禁止轮换，私钥/密码/Token 不回显。
- VolumeSnapshot 创建支持显式 `snapshotClass`，未指定时自动选择集群默认类或唯一类；快照列表/集群同步保留源 PVC、SnapshotClass、restoreSize 与 Ready 状态，并通过独立 `origin` 标记避免通用 `source=k8s` 覆盖源 PVC。
- 从快照恢复 PVC 继承源 PVC 的 StorageClass、容量、AccessModes 与 VolumeMode，并支持请求覆盖；恢复前校验真实 VolumeSnapshot `readyToUse`；删除快照会真实触发 VolumeSnapshotContent 按 deletionPolicy 清理。
- 存储卷快照页面加载真实 VolumeSnapshotClass 选择器，不再需要手工 YAML 指定驱动。
- Pod 交互终端补齐多容器选择：打开终端时从真实 Pod 读取 containers 列表，单容器自动连接，多容器可切换并重新申请一次性 ticket；cluster 内部 K8s 代理对 Upgrade/SPDY 请求改用显式禁用 HTTP/2 的标准 HTTP/1.1 传输，解决 `SPDY/3.1` 被 HTTP/2 拒绝及 101 非可写 Body 问题。

本地 OrbStack 真实验收（临时 MySQL 库与测试 Namespace，验证后已清理）：

- ReplicaSet typed 列表/摘要/删除可观测到真实 Deployment owner、revision、镜像与控制器重建行为。
- PV 通过 typed API 完成创建 1Gi → 更新 2Gi/回收策略 → 删除，`kubectl` 状态一致。
- PDB、LimitRange、ResourceQuota 通过 typed API 完成创建、更新、删除，`kubectl` 中 spec 同步变化；写入进入 `security_audit_logs`。
- 模拟 Project 控制器托管 ResourceQuota 后，typed DELETE、通用资源 DELETE/PUT、workload YAML 均返回 403，`kubectl` 中 `spec.hard` 未被修改。
- 无下游 ClusterRoleBinding 的 `developer` 账号调用 typed ReplicaSet 列表被 Kubernetes impersonation 以 403 拒绝。
- 当前 OrbStack 未安装 `snapshot.storage.k8s.io/v1 VolumeSnapshotClass` CRD，typed 查询明确返回 404，不伪造快照类或 VolumeSnapshot 成功结果。
- 高级 Deployment：typed API 创建后 `kubectl` 可观测 CPU/内存、env、端口、livenessProbe、ServiceAccount、tolerations、SecurityContext、volumeMount、terminationGracePeriodSeconds；部分更新保留未传字段，显式 `env:[]`/`probe:null`/空资源量可正确清除。
- CronJob：advanced PodTemplate 字段真实写入 `spec.jobTemplate.spec.template.spec`。
- NetworkPolicy：完整 Ingress 规则写入并可从 Kubernetes 读回；空规则默认拒绝在未确认时返回 400，确认后可更新，`kubectl` 中 policyTypes/ingress/egress 与请求一致。
- Workload 控制器字段：Deployment RollingUpdate → Recreate、RollingUpdate 参数、进度/历史限制；StatefulSet Parallel + 双 PVC 模板 `data:1Gi`/`wal:512Mi` 真实创建并完成 PVC Binding；DaemonSet RollingUpdate/maxUnavailable；Job 并发/重试/Deadline/TTL；CronJob Forbid/时区/暂停/历史限制及更新后时区清除全部与 `kubectl` 一致。验收同时修复了前端清除数值字段时 `null` 触发后端空指针 panic。
- ConfigMap：data + 两个 binaryData 创建、仅更新 data 时 binaryData 保留、设置 immutable 后 data 更新与改回 false 均被拒绝；data 动作真实返回 `values`/`binaryValues`。Service：LoadBalancer 多端口 targetPort/nodePort/appProtocol、流量策略、会话亲和、externalIPs/sourceRanges/class/IP 选项创建与更新均与 `kubectl` 一致。Ingress：多域名多路径多后端、TLS、defaultBackend 创建与后续替换/清空均真实生效；摘要域名已验证去重。
- Secret：Pod envFrom/volume 与 Deployment secretKeyRef 引用可被 references 动作发现；Secret immutable 后 data 更新返回 400，values 动作真实返回明文和 immutable。Project BasicAuth 凭据从 olduser/oldpass 轮换为 newuser/newpass 后 Kubernetes Secret 同步更新；凭据标记 immutable 后轮换返回 400。
- CSI 快照全链路（临时安装官方 external-snapshotter v8.7.1 CRD/controller 与 hostpath CSI driver v1.19.0；因 registry.k8s.io 本地 502，使用官方镜像镜像源拉取同版本镜像）：Kcloude 创建 StorageClass/PVC 并写入 `csi-snapshot-proof`；创建 VolumeSnapshot 后真实绑定 VolumeSnapshotContent（driver `hostpath.csi.k8s.io`、snapshotHandle、restoreSize 1Gi、readyToUse=true）；Kcloude 列表同步为 `source=p3f-pvc`、`snapshotClass=csi-hostpath-snapclass`、`status=Ready`；从快照恢复的 PVC 继承 `csi-hostpath-sc`/1Gi/RWO，挂载后读回 `csi-snapshot-proof`；删除快照后 VolumeSnapshot 与 VolumeSnapshotContent 均清理。验证后 CRDs、controller、hostpath CSI、RBAC、CSIDriver、SnapshotClass、StorageClass、PVC 与临时数据库全部删除。
- P3 最终综合验收矩阵：通过 Kcloude 创建 Project 并绑定新 Namespace 后，真实生成 `np-default`（labels、Ingress peer selector）；同 Project Pod 访问目标 HTTP 服务成功，外部 Namespace Pod 访问超时被 NetworkPolicy 拒绝；解除绑定后 Namespace Project 标签与 `np-default` 均清理。多文档 YAML 对 ConfigMap+Deployment 执行 Diff（2 个资源均报告变更）、dry-run Apply（2 results、applied=0、未创建对象）、真实 Apply（applied=2），随后 v2 多文档 Diff 报告 ConfigMap/Deployment 变更并 Apply 更新到 v2、replicas=2、env RELEASE=v2。Pod 终端通过 `terminalTicket` + WebSocket + 内部 SPDY exec 真实执行 `echo TERMINAL_RESULT_42`，输出回显与执行结果均出现两次匹配。验证后 Namespace、外部测试 Pod、临时服务与数据库全部清理。

仍需继续：

- P3 资源面核心实现与验收已完成；非阻塞可选项为 ConfigMap 引用关系展示与 Longhorn 分布式环境实测（CSI 接口语义已由官方 hostpath CSI 真实 E2E 覆盖）；
- Longhorn/CSI、VolumeSnapshot/VolumeSnapshotClass 真实生命周期 E2E（需先安装 CSI 快照驱动与 snapshot CRD/controller）；
- Project NetworkPolicy、Pod 交互终端和多文档 YAML Apply/Diff 的完整 OrbStack 验收矩阵。

### 6.1 目标

使 Kcloude 对 Rancher 管理的核心 K8s 资源提供完整、真实、可被 RBAC 约束的 CRUD、YAML、状态、事件、日志和批量能力。

### 6.2 工作内容

1. **通用资源框架**
   - 统一资源 identity（cluster + namespace/project + name）、状态和条件模型。
   - 支持完整 K8s YAML apply、diff、编辑、导出。
   - 增加 discovery/CRD schema 与通用资源浏览（DynamicSchema 等价）。
   - 防止 system namespace/Kcloude 自身组件被误删。

2. **工作负载**
   - Deployment/StatefulSet/DaemonSet/Job/CronJob：完整 spec、状态、动作、事件。
   - 增加 ReplicaSet。
   - 完整容器/探针/卷/ServiceAccount/亲和性/容忍度/安全上下文等编辑能力。
   - Pod：日志（多容器/尾行/时间）、事件、exec/terminal、重启/删除（按权限）。
   - 补齐 Pod 资源使用展示和失败原因。

3. **网络**
   - Service 完整 spec/类型/端口/LoadBalancer 状态。
   - Ingress 完整规则/TLS/IngressClass/状态。
   - NetworkPolicy 完整规则。
   - Endpoints/DNS/Ingress Controller 真实发现。
   - Project NetworkPolicy 完整集成。

4. **存储**
   - 区分 PV 与 PVC，增加 PV 视图/绑定关系。
   - PVC 完整 spec/扩容/状态/配额前置校验。
   - StorageClass 完整参数与默认类约束。
   - VolumeSnapshot/SnapshotClass 完整生命周期。

5. **配置与 Project 资源**
   - ConfigMap/Secret 完整 spec、binaryData、immutable、引用关系。
   - Secret 脱敏/查看/轮换/审计符合 Rancher 语义。
   - ServiceAccount、Certificate、Registry/DockerCredential、SSH/BasicAuth 等 Project 资源。
   - PDB、LimitRange、ResourceQuota 等策略资源。
   - HPA 保留真实 K8s HPA，并与监控指标/权限/配额联动。

6. **实时性**
   - Watch/informer 驱动状态更新与事件中心。
   - 资源删除/创建后的异步状态、重试与审计。

### 6.3 验收

1. 使用本地 OrbStack 集群对每类资源执行真实创建、更新、删除、YAML apply/diff。
2. 无权用户/Project 外用户无法读取或修改资源；YAML 入口同样受 RBAC 限制。
3. 重启/伸缩/终止/删除等动作会改变真实 K8s 状态，不只改 DB。
4. 资源状态、事件、日志与 `kubectl get` 结果一致；断线后能重新对齐。
5. Project Quota/LimitRange/NetworkPolicy 实际影响资源创建。

## 7. P4：应用、Helm、Catalog 与 GitOps

### 7.0 当前实施进度（P4 第一至第三阶段完成）

已完成：

- 接入 Helm SDK v3.22.2（与当前 K8s Go 依赖对齐），通过自定义 `RESTClientGetter` 使用当前登录用户的下游 Kubernetes impersonation，Helm storage 使用真实 `helm.sh/release.v1` Secret。
- 新增全局 `workload/catalog-repos` 资源与 Kcloude 风格“Chart 仓库”页面，支持 HTTP/HTTPS、OCI（单仓库及 Registry 根枚举）、Git（优先 index.yaml，否则扫描 Chart 目录/tgz）三类 Catalog 的刷新、缓存、错误状态、手动刷新、编辑与删除。
- Catalog 支持 HTTP Basic / OCI Basic / Git HTTPS Basic 与 SSH 私钥认证；密码和私钥使用 AES-GCM 加密落库并通过 `Hidden` 字段隐藏，支持 CA Bundle、TLS 跳过校验、OCI Plain HTTP 与受控跨源基础认证。
- Chart 详情按需读取真实归档并返回默认 values、`values.schema.json`、`questions.yaml`、README；图标通过受保护的 Kcloude 代理读取并支持 SVG/PNG 等格式。
- Catalog RBAC：所有登录用户/Developer/Viewer 可读；新增全局 `catalog-manage` 角色可管理仓库；Catalog 仓库映射为 Global Scope。
- Helm App 改为真实生命周期：
  - install：从 Catalog 缓存解析 Chart URL，下载 tgz 并由 Helm SDK 安装，等待真实资源就绪；
  - upgrade：支持切换 Chart 版本与显式 values；留空 values 时复用上一版本用户 values；
  - rollback：调用 Helm Rollback 到指定 revision；
  - uninstall：调用 Helm Uninstall 真实删除资源与 Release Secret，并删除平台记录；
  - values/history 继续从真实 Release Secret 读取；
  - Chart 更新后同步修正平台记录的 `chartSource`，避免元数据停留在旧版本。
- 新增 `workload/helm-operations` 异步操作任务表与后台队列：
  - 支持 install/upgrade/rollback/uninstall，记录 Pending/Running/Succeeded/Failed、进度、错误、结果、日志与起止时间；
  - 操作中保存用户身份/角色/组，后台执行仍使用 Kubernetes impersonation，下游 RBAC 是最终边界；
  - 失败操作可重试，生成新操作并保留 `retriedFrom`/`attempt`；操作记录不可通过通用 API 修改或删除；
  - 每次成功/失败写入安全服务审计日志；支持重启恢复（Pending 重新入队，Running 标记中断失败）；
  - Helm App 直接创建/编辑/删除被拒绝，必须走真实 Helm 操作流程。
- Helm Catalog/操作相关 RBAC、网关集群范围判断与 MySQL 初始化脚本同步更新；`workload` 镜像加入 `git` 与 `openssh-client`。
- 保留 Kcloude 自定义 `delivery_gitops_apps` / `delivery_releases` 业务，不与 Fleet 混淆。
- Helm 操作在系统 Namespace 仍禁止普通 CRUD，下游 Kubernetes RBAC 为最终边界。

本地 OrbStack 第一轮真实验收（HTTP Helm 仓库，含 p4-demo 1.0.0/1.1.0；验证后清理）：

- Catalog 创建后真实拉取 index.yaml：`chartCount=1`、`versionCount=2`、状态 Active；refresh 动作再次成功。
- Install 1.0.0：Helm SDK 创建真实 ConfigMap/Deployment 和 `sh.helm.release.v1.p4-release.v1` Secret；values/history 与 `kubectl` 一致。
- Upgrade 到 1.1.0：ConfigMap 从 `custom-v1` 变为 `custom-v2`，Deployment replicas 从 1 变为 2，Helm Secret revision 2；平台 `chartSource` 修正为 1.1.0 URL。
- Rollback 到 revision 1：ConfigMap 恢复 `custom-v1`、replicas 恢复 1，生成 revision 3 且状态 deployed。
- 留空 values 升级并复用旧 values：chartSource 指向 1.1.0，但用户 values `custom-v1`/replicas 1 保持；生成 revision 4。
- Uninstall：ConfigMap、Deployment、全部 Helm Release Secret 与平台行均删除。
- 无下游 K8s RBAC 的 `developer`：可读取全局 Catalog，但 Helm install 被下游 impersonation 以 `configmaps ... is forbidden` 拒绝，未创建任何资源。

本地 OrbStack 第二轮真实验收（HTTP 本地仓库、OCI `registry:2`、本地 Git 仓库，Chart `p4-async-demo` 1.0.0/1.1.0；验证后清理）：

- HTTP、OCI 单仓库、OCI Registry 根枚举、Git Catalog 均刷新为 Active：`chartCount=1`、`versionCount=2`；四类仓库的 Chart info 均返回 `valuesSchema`、`readme`、`questions`，图标代理均返回 `image/svg+xml`。
- Catalog 密码更新后响应不返回明文/密文；MySQL 中保存 `enc:v1:` 密文且无明文 `password` 字段；离线 HTTP 仓库落库为 `Error` 并带真实连接错误。
- 异步 OCI install 1.0.0：操作 Succeeded，ConfigMap=`custom-v1`、Deployment replicas=1、Helm Secret revision 1 deployed。
- 异步 Git upgrade 到 1.1.0：ConfigMap=`custom-v2`、revision 2 deployed，平台 `chartSource` 指向 Git commit 与路径。
- 异步 rollback 到 revision 1：ConfigMap 恢复 `custom-v1`，生成 revision 3 deployed。
- 异步 HTTP upgrade 留空 values：复用 `custom-v1`，生成 revision 4 deployed。
- 异步 uninstall：ConfigMap、Deployment、全部 Helm Release Secret 与平台行均删除。
- 失败与重试：目标 Namespace 不存在导致操作 Failed；创建 Namespace 后对失败操作执行 retry，生成 attempt=1 新操作并 Succeeded，资源真实创建。
- 队列 impersonation：无下游 K8s RBAC 的 Developer 提交异步 install，操作 Failed 且错误为 `configmaps ... is forbidden`，未创建任何资源。
- RBAC：`catalog-manage` 用户可创建/刷新/删除 Catalog，但不能创建 Helm 操作；受限集群 Viewer 无 cluster 参数可读取全局 Catalog，读取 Helm 操作仍要求 cluster 参数。
- 审计：成功/失败的 install、upgrade、rollback、uninstall 均写入安全审计，失败 Developer 操作用户为 `p4dev`。

- 新增独立 `kcloude-fleet` 服务（端口 9012）与 `fleet_settings` 表：选择已导入集群作为管理集群，异步安装/卸载 Rancher v2.11 对应 Fleet chart `106.0.0+up0.12.0`（`fleet-crd` + `fleet`），状态直接查询 CRD、Deployment、Helm Secret 和 `fleet-local/local` 集群；支持 `FLEET_CHART_BASE_URL` 镜像覆盖。
- 新增 Fleet 真实 CRD API：Workspace、GitRepo（含凭据 Secret、targets、paths、pollingInterval）、Bundle、BundleDeployment、Cluster、ClusterGroup；支持目标集群注册/移除、`sync`、`pause`、`resume`、`correct-drift`，所有状态读取真实 `fleet.cattle.io/v1alpha1` 对象。
- 新增 Fleet Workspace RBAC：`fleetworkspaces-manage`、`fleetworkspace-admin`、`fleetworkspace-member`、`fleetworkspace-readonly`，按 Rancher `inheritedFleetWorkspacePermissions` 语义匹配资源/动作并保护 `fleet-local`；Gateway 传递 `workspace`，Auth 将 GlobalRoleBinding 同步为管理集群 Fleet Workspace Namespace 内真实 RoleBinding；Workspace 元数据列表由平台只读身份返回，Workspace 内 CRD 操作继续使用用户 impersonation。
- 新增 Kcloude 风格 Fleet 页面：管理集群/安装状态、Workspace 选择与创建、GitRepo 生命周期、Bundle/BundleDeployment/漂移、Cluster/ClusterGroup 注册；菜单与页面把 Fleet、Kcloude 自有 GitOps、Kcloude 自有发布明确区分。

本地 OrbStack 第三轮真实验收（Fleet chart `106.0.0+up0.12.0`，本地 smart Git 仓库，验证后卸载清理）：

- Fleet 真实安装成功：13 个 `fleet.cattle.io` CRD、`fleet-controller`、`gitjob`、`fleet-agent` Ready，`fleet-local/local` 与默认 ClusterGroup Ready。
- GitRepo 在 `fleet-local` 同步本地 smart Git 仓库：commit `44fbcdd` → Bundle `apps-apps` → BundleDeployment Ready → 目标 Namespace 中真实 ConfigMap 创建；修改 Git 到 commit `dbc658a` 后自动同步并更新 ConfigMap。
- 暂停 GitRepo 后推送 commit `317639e`：状态为 OutOfSync 且 ConfigMap 保持旧值；恢复后同步到 `317639e` 并更新 ConfigMap。
- 手动修改目标 ConfigMap：BundleDeployment `status.modifiedStatus` 报告真实漂移；通过 Kcloude `correct-drift` 更新父 GitRepo 的 `spec.correctDrift.enabled=true`，Fleet agent 恢复 ConfigMap 并清除 drift。
- Git 中写入非法 YAML：GitRepo Ready=False 并返回 `yaml: line 6` 错误；修复 Git 后调用 `sync` 使 `forceSyncGeneration` 从 0 变为 1，BundleDeployment 恢复 Ready。
- Workspace/RBAC：创建 `team-a` 后 Auth 自动生成 `kcloude-fleet-ws-*` ClusterRole 与 `team-a` 内 RoleBinding；`fleetworkspace-member` 可通过 impersonation 创建/读取 GitRepo，`fleetworkspace-readonly` 可读不可写，普通 `user` 被拒绝，`fleet-local` 对非 admin 拒绝，管理集群本地目标重复注册返回 400。
- GitRepo/ClusterGroup 删除后 Fleet 清理对应 Bundle/ConfigMap；Fleet 卸载后 CRD 与 Fleet controller/GitJob/Agent Deployment 均删除。

第三阶段边界：

- OrbStack 只有一个导入集群，本地验收覆盖管理集群自注册与 `fleet-local` 目标；其他已导入集群的 Fleet Cluster 注册/Secret 创建链路已实现，但未用第二个真实集群复测。
- 本地 Git 验收使用集群内可达的 `git://` smart 协议；HTTP(S)/SSH Git 使用同一 Fleet GitRepo CRD 与 Secret 引用路径。

### 7.1 目标

实现 Rancher 的 Catalog/Helm 应用和 Fleet GitOps 能力，同时保留 Kcloude 自定义 GitOps 与发布管理。

### 7.2 工作内容

- Catalog：
  - Helm HTTP/OCI/Git 仓库（按 Rancher v2.11 支持范围）；
  - chart index 刷新、缓存、错误/重试状态；
  - chart 列表/详情/版本/values schema/图标。
- Helm App：
  - 真实 install/upgrade/rollback/uninstall；
  - release 名称/命名空间/版本/values/失败信息/history；
  - 与 Project/RBAC 联动；
  - 系统 namespace 保护；
  - 操作异步任务和审计。
- Fleet：
  - 接入 Fleet chart/CRD；
  - GitRepo、Bundle、BundleDeployment、ClusterGroup、Target 等资源；
  - 多集群选择、同步状态、drift、失败重试；
  - Fleet Workspace 权限与 GlobalRole 绑定；
  - 前端展示仓库/目标/集群/部署状态。
- Kcloude 独有 GitOps/发布：
  - 保留 `delivery_gitops_apps` 与 `delivery_releases` 业务；
  - 与 Fleet 模式在 UI/API 中明确区分；
  - 增加多集群/Project 权限支持，不冒充 Fleet。

### 7.3 验收

1. 本地集群安装/升级/回滚/卸载一个 Helm chart，Kubernetes 资源真实变化。
2. Helm values/history/失败状态与 `helm`/K8s secret 状态一致。
3. Fleet GitRepo 同步到本地 OrbStack 集群，Bundle/Deployment 状态可见；修改 Git 产生 drift/同步，失败可诊断。
4. 受限用户只能操作其 Project/集群范围的应用。
5. Kcloude 自定义 GitOps/发布功能仍正常，有自己的状态和边界说明。

## 8. P5：可观测性与通知

### 8.1 目标

真实接入 Prometheus、Grafana、Alertmanager、Logging 组件；保留 Kcloude 现有页面风格和 ES/MySQL 降级能力。

### 8.2 工作内容

- 监控栈：
  - Prometheus、Grafana、 exporters/CRD 安装与状态；
  - 数据源配置、告警规则、ServiceMonitor/PodMonitor（如按 Rancher 支持）。
- 指标/仪表盘：
  - Prometheus query/range API；
  - 集群/节点/命名空间/工作负载指标；
  - Kcloude 自研监控 Dashboard（不嵌入 Rancher UI，可按需嵌入 Grafana）。
- 告警：
  - PrometheusRule/AlertmanagerConfig 真实资源；
  - rules/test/evaluation 状态；
  - Receiver/route/silence/恢复事件；
  - 对接通知渠道。
- 通知：
  - 保留邮件/Webhook/企业微信；
  - 扩展 Slack/PagerDuty/WeCom/SMS 等（按 Alertmanager/项目依赖能力）；
  - 真实发送测试、失败重试、密钥脱敏、审计。
- 日志：
  - Fluent Bit/Logging Operator（或等价）采集；
  - Flow/ClusterFlow/Output/ClusterOutput CRUD/状态；
  - 日志到 Kafka/ES/MySQL 的链路；
  - 前端查询/过滤/排序/分页/时间范围；
  - ES 不可用回退 MySQL 继续保留。
- 事件中心：
  - K8s Events watcher；
  - cluster/namespace/resource 过滤；
  - 与告警、日志、工作负载关联。

### 8.3 验收

1. 本地集群真实部署或接入 Prometheus/Grafana，能查询节点/命名空间/工作负载指标。
2. 创建一条触发告警的规则，Prometheus 评估后事件/通知/静默/恢复全链路可验证。
3. 邮件/Webhook/企业微信至少各有一个可用测试目标；短信真实可用或返回明确依赖未配置。
4. Fluent Bit/Logging 链路采集一个测试 Pod 日志，可在 Kcloude 日志中心按集群/Pod/关键字检索；ES 关停后回退正常。
5. 日志/告警/事件受 RBAC 和 Project 范围约束。

## 9. P6：备份、CIS、Pod Security、运维安全

### 9.1 目标

接入 Rancher 对应的备份、CIS、PSA 业务能力，同时保留 Kcloude 自有卷快照备份和巡检。

### 9.2 工作内容

- Velero 或兼容备份组件：
  - 安装/接入、集群凭据、存储位置；
  - Backup/Restore/Schedule CRUD、执行、状态、日志、保留策略；
  - 备份/恢复权限与审计；
  - 使用真实集群测试。
- CIS Benchmark/ClusterScan：
  - 接入 Rancher CIS chart/CRD 或等价扫描；
  - 扫描配置、运行、结果、报告、重扫；
  - 与 Project/Namespace/集群范围关联。
- Pod Security Admission：
  - PSA 配置模板；
  - Namespace 绑定；
  - 违规 Pod 创建拦截/提示。
- 安全扫描：
  - Kcloude 现有 `security_checks` 保留为自有规则；
  - RBAC/证书/工作负载安全规则补齐；
  - 与 CIS 结果区分。
- Kcloude 独有运维能力：
  - 卷快照备份策略/恢复/定时调度；
  - 巡检任务/报告/调度；
  - 增加 RBAC、Project 范围、失败重试、审计。

### 9.3 验收

1. 在本地集群创建 Velero Backup，备份真实资源并恢复到一个测试命名空间；失败状态明确。
2. 运行一次 CIS/ClusterScan（或可用等价），展示真实结果与报告。
3. PSA restricted/baseline 配置后，创建违规 Pod/资源被 K8s 拒绝或记录违规。
4. Kcloude 现有卷备份、恢复、巡检仍真实可用并受权限约束。

## 10. P7：系统设置、审计、Feature Flags 与收尾

### 10.1 目标

让 Rancher 相关全局设置与 Feature Flag 全部被真实消费，完成审计/Support Bundle/动态资源收尾，并清理未实现占位和假成功。

### 10.2 工作内容

- 按 Rancher `pkg/settings/setting.go` 与 `pkg/features/feature.go` 逐项盘点：
  - 形成“设置/Feature → 消费方 → 测试”清单；
  - 实现 Rancher 对齐项；
  - 保留 Kcloude 独有项；
  - 未实现项必须删除/禁用/明确拒绝。
- 设置项：
  - Session/Token、密码策略、MFA、审计留存、默认集群、自动刷新、通知、Audit Forward、许可等。
- Feature Flags：
  - Fleet、Monitoring、Logging、Istio、CIS 等依赖型功能启停与依赖校验。
- 审计：
  - 覆盖认证、RBAC、Project/Namespace/Quota、集群导入、所有 K8s 写操作、Helm/Fleet/备份/安全扫描；
  - 审计查询/保留/ES 回填/MySQL 回退；
  - 审计转发 Webhook/Syslog/Kafka 完善。
- Support Bundle：
  - 生成、脱敏、下载，权限限制；
  - 包含配置、版本、集群摘要、组件状态、最近错误日志（按范围）。
- 动态资源/CRD：
  - discovery/schema；
  - 通用列表/详情/YAML；
  - 与 RBAC/Project 集成。
- 清理：
  - 移除“保存即成功/假状态/未接入却展示可用”的接口与按钮；
  - 更新部署文档、Compose/Helm/环境变量、迁移脚本、测试说明。

### 10.3 验收

1. 每个保留的设置/Feature 有消费方和自动化/集成测试。
2. 生效与未生效项清单完整，无“可保存但无效”的不可见空转。
3. 关键写操作均产生可查询审计；Webhook/Syslog/Kafka 至少一种转发真实验证通过。
4. Support Bundle 生成成功且不泄露 Secret/Token/密码。
5. 动态 CRD/资源浏览可用，受 RBAC 限制。
6. 全部旧占位/假成功被清理或返回明确错误。

## 11. 外部依赖与本地测试方案

### 11.1 依赖分层

| 类别 | 依赖 | 使用阶段 | 本地测试方式 |
| --- | --- | --- | --- |
| 平台基础 | MySQL、Redis、Kafka、Elasticsearch | 全程/P1/P5 | `backend/deploy/docker-compose.yml`（已有） |
| 集群/资源 | OrbStack Kubernetes | P1-P7 | 本机现有集群 |
| Helm/Catalog | Helm SDK/Helm release secret/K8s API | P4 | OrbStack + 公共测试 chart |
| GitOps | Fleet chart/CRD + Git 仓库；ArgoCD 可选 | P4 | OrbStack 安装 Fleet，测试 Git 仓库 |
| 监控 | Prometheus、Grafana、exporters/CRD | P5 | OrbStack 安装或 Compose 接入 |
| 日志 | Fluent Bit/Logging Operator、Kafka、ES | P5 | OrbStack + Docker Compose |
| 备份 | Velero | P6 | OrbStack + 测试对象存储（MinIO 可选） |
| 存储 | CSI/hostpath；Longhorn 视环境 | P3/P6 | OrbStack 用可用 CSI，Longhorn 另验 |
| 认证 | AD/LDAP/FreeIPA/SAML/OIDC/GitHub/Google/Azure/Keycloak 等测试 IdP | P1 | mock/协议测试 + 可用真实 IdP |

### 11.2 K8s 测试约定

- 使用唯一前缀命名空间（例如 `kcloude-e2e-<timestamp>`），测试后清理。
- 不删除 `kube-system`/Kcloude 系统命名空间/系统组件。
- 所有测试输出的资源名称、集群名、租户 code 可追踪。
- 任何跨阶段真实测试都必须记录：命令/接口、期望 K8s 状态、实际结果、失败日志。
- 破坏性操作（drain、删除集群、恢复、Helm uninstall、Velero restore）在独立测试命名空间/测试集群对象上执行。

## 12. 测试与质量门禁

### 12.1 每个阶段的通用门禁

1. `bash scripts/test-all.sh` 全部通过。
2. `cd kcloude-web && npm run build` 通过。
3. 新增 Go 单元测试覆盖权限/状态机/校验/错误路径。
4. 新接口有真实 K8s/外部依赖集成测试，不能只测 mock DB。
5. 数据库迁移在空库和已有测试数据上各执行一次。
6. 完成阶段验收和差距矩阵状态更新。

### 12.2 权限回归矩阵

至少覆盖：

- 未登录 → 401；
- 普通用户访问 Project 外资源 → 403；
- Project Viewer 读允许/写拒绝；
- Project Member 受限写；
- Project Owner 管理 Project/成员/配额；
- Cluster Member 查看集群资源；
- Cluster Owner 管理集群成员/集群范围；
- Global Admin 全平台；
- API Token 继承绑定用户权限和 TTL；
- Group Principal 授权在成员进出后生效；
- 管理员保护、系统 namespace 保护、不可绕过 YAML/exec/GitOps/Helm。

### 12.3 假成功检查

每个阶段结束搜索并验证：

- 只更新 DB 状态但未调用真实 K8s/组件的 action；
- 返回 200 但未执行或忽略依赖错误的接口；
- 前端disabled/占位与实际 API 不一致；
- 设置项无消费方。

## 13. 变更管理与文档

- 每阶段开始前先读取当前工作树，不覆盖已有未提交修改。
- 每阶段产出/更新：
  - `docs/RANCHER_FEATURE_GAP_ANALYSIS.md` 的状态和证据；
  - 本计划中的阶段完成情况；
  - 数据库迁移/部署/配置说明；
  - 外部依赖安装和本地联调说明；
  - 测试结果。
- 建议按阶段提交，但提交前需确认用户是否需要保留当前未提交改动。

## 14. 进入 P1 前需要确认

1. **租户多集群映射**：采用 P0 第 7.1 节的推荐方案（逻辑租户 1:1 到 Project 标识，在每个绑定集群物化同名 Project），还是限制租户只能绑定一个集群？
2. **认证 Provider 测试 IdP**：是否有可用测试 IdP 配置；若无，按 mock/协议测试推进并在有真实 IdP 时补端到端测试。
3. **本机 Longhorn 约束**：是否接受测试环境用可用 CSI/hostpath 驱动验证存储/快照接口，Longhorn 真实集群另验；或者要求本机 OrbStack 必须跑通 Longhorn。

确认后从 P1-A/P1-B 开始实现。

