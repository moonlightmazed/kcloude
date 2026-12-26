# Kcloude × Rancher v2.11.0 功能差距分析（P0）

## 1. 分析结论摘要

- 基准版本：Rancher `v2.11.0`（`/Users/atap/Code/open-source/rancher`，tag 精确匹配）。
- Kcloude 基准：当前工作树，`main` 提交 `2fe125f` 加上未提交改动。
- 本阶段只做分析，不修改业务代码。
- 本地测试集群：OrbStack，单节点 `Ready`，Kubernetes `v1.36.5+orb1`。
- 当前基线：`bash scripts/test-all.sh` 全部通过；`kcloude-web` 生产构建通过。

### 总体判断

Kcloude 已经具备 Kubernetes 资源管理的基础闭环，并且现有工作树已经修复了大量“只改数据库、不操作真实 K8s”的问题。当前主要差距不在单个资源 CRUD，而在：

1. **Rancher 平台级模型缺失**：Global Role、Role Template、Cluster/Project Role Template Binding、Group Principal、Projects 与 Namespace 归属、Project/Namespace Quota 尚未落地。
2. **当前权限不是 Rancher RBAC**：Kcloude 基于角色名约定和 `developer`/`admin` 判断权限，下载集群凭据后由平台后端直接操作 K8s，没有把 Rancher 的用户/组权限映射为下游集群 RBAC。
3. **仅支持本地登录**：Rancher v2.11.0 源码中的 15 个认证 Provider 尚未接入，前端仍然显示“未接入”的禁用开关。
4. **导入集群只做了 kubeconfig 直连**：没有 Rancher 的 Cluster Registration Token、Agent 部署/连接状态、集群成员绑定和基于用户的 kubeconfig。
5. **多个 Rancher 生态能力仍为占位或部分实现**：Helm 变更类操作、Catalog、Fleet、Monitoring、Logging、CIS、Alertmanager、ServiceAccount/Registry/Certificate 等。
6. **Kcloude 现有独有功能应保留**：MFA、许可证、成本账单、工单、巡检、发布管理、卷快照备份策略等不删除，后续与新的 Project/RBAC/审计体系整合。

### 差距统计

本次矩阵共 101 项，其中：

| 分类 | 数量 | 含义 |
| --- | ---: | --- |
| `implemented` | 2 | 主要业务行为已存在，仍需纳入 Rancher RBAC 与验收 |
| `partial` | 38 | 有基础闭环，但缺少完整字段/生命周期/权限/依赖或状态闭环 |
| `missing` | 40 | Kcloude 尚未实现，或只有配置项/占位按钮 |
| `different` | 7 | 已有相似能力，但业务语义与 Rancher 不一致 |
| `custom-only` | 10 | Rancher v2.11.0 没有对应能力，按已确认决策保留 |
| `not-applicable` | 4 | 与“仅导入现有集群”或 Kcloude 自有 UI 方向冲突，不纳入对齐 |

## 2. 已确认的范围与约束

### 纳入范围

- Rancher `v2.11.0` 的全部业务能力，除明确标注为 `not-applicable` 的项目。
- 集群范围为“导入现有集群”：导入、注册、Agent、状态、访问、成员、节点、断开与清理。
- Rancher v2.11.0 源码中存在的全部认证 Provider。
- 需要真实接入 Prometheus、Grafana、Logging、CSI/Longhorn、Velero、Helm、Fleet/ArgoCD、Kafka、Redis、Elasticsearch 等依赖。
- 允许调整 MySQL 结构、服务内模块、API 和前端菜单/页面。
- Kcloude 租户直接映射为 Rancher Project。
- Kcloude 独有功能全部保留。
- 前端允许大幅提升，但保持 Kcloude 自己的 Ant Design 视觉风格。
- 使用本机 OrbStack Kubernetes 集群做真实联调。

### 不纳入 Rancher 对齐范围

- RKE2/K3s 新建集群。
- EKS/GKE/AKS 托管集群创建。
- Machine Driver、Node Template、Node Pool、云厂商节点供给。
- Rancher 的集群模板/从模板创建集群。
- Rancher `provisioningv2` 中只服务于新建集群的 reconciler。
- Rancher 自有 UI 插件与导航扩展机制（Kcloude 前端体系不同）。
- 仅适用于 Rancher 自己创建的 RKE 集群的 ETCD 备份/恢复控制器逻辑；Kcloude 自有卷备份继续保留。

## 3. 当前架构与实现盘点

### 3.1 后端服务

| 模块 | 端口 | 当前资源/能力 | 主要源码 |
| --- | ---: | --- | --- |
| gateway | 8080 | 登录、JWT 校验、角色名授权、API Token 校验、转发、审计、登录限流、总览指标、许可证门禁 | `kcloude-gateway/cmd/server/*.go` |
| auth/security | 9006 + Kitex 8881 | 用户、角色名、租户登记、审计日志、安全检查、个人资料、MFA、密码策略、审计转发、Kafka 审计 | `kcloude-auth/cmd/server/*.go`、`kcloude-auth/internal/rpc/*.go` |
| cluster | 9001 | kubeconfig 导入、集群列表、节点同步、cordon/uncordon/drain、运维台账、集群清理 | `kcloude-cluster/cmd/server/*.go` |
| workload | 9002 | Deployment/Pod/StatefulSet/DaemonSet/Job/CronJob/Helm 查看、YAML apply、Pod 日志/事件/受限命令执行 | `kcloude-workload/cmd/server/*.go` |
| network | 9003 | Service、Ingress、NetworkPolicy、Ingress Controller 聚合 | `kcloude-network/cmd/server/*.go` |
| storage | 9004 | PVC、StorageClass、VolumeSnapshot 创建/恢复/扩容 | `kcloude-storage/cmd/server/*.go` |
| config | 9005 | ConfigMap、Secret、HPA 及 HPA 本地评估循环 | `kcloude-config/cmd/server/*.go` |
| observability | 9007 | 告警规则、告警事件、日志查询；Prometheus 查询评估；Kafka 告警/日志消费；ES 查询回退 | `kcloude-observability/cmd/server/*.go` |
| ops | 9008 | 卷快照备份策略/恢复、巡检任务与定时执行 | `kcloude-ops/cmd/server/*.go` |
| delivery | 9009 | 自定义 GitOps 应用（git checkout/apply/diff/rollback）、发布记录与 reconcile | `kcloude-delivery/cmd/server/*.go` |
| operation | 9010 | 成本计量、账单、工单（Kcloude 独有） | `kcloude-operation/cmd/server/*.go` |
| system | 9011 | 系统设置、通知渠道、许可证、API Token | `kcloude-system/cmd/server/*.go` |

### 3.2 数据与公共能力

- 初始化 schema 当前共 36 张表，全部集中在 `backend/deploy/mysql/init/01_schema.sql`。
- 绝大多数资源采用 `id + name + data JSON + created_at + updated_at + identity_key` 模型，核心元数据仍在 JSON 中，未建模 RoleTemplate、Binding、Project、Namespace、Group 等关系。
- 公共资源框架位于 `kcloude-common/crud`，支持通用 CRUD、动作、集群范围过滤、缓存、唯一约束和部分外部资源钩子。
- 网关鉴权位于 `kcloude-common/middleware`、`kcloude-gateway/cmd/server/authorize.go`。

### 3.3 Rancher 源码中的关键业务依据

| 领域 | Rancher 源码依据 |
| --- | --- |
| 用户/Token/认证 Provider | `pkg/apis/management.cattle.io/v3/authn_types.go`、`pkg/auth/providers/providers.go`、`pkg/auth/providers/*`、`pkg/auth/tokens/*` |
| RoleTemplate/GlobalRole/Project/Binding | `pkg/apis/management.cattle.io/v3/authz_types.go`、`pkg/data/management/role_data.go`、`pkg/controllers/management/auth/*` |
| 用户/组/Principal | `pkg/auth/principals/*`、`pkg/auth/providerrefresh/*`、`pkg/controllers/management/auth/user.go` |
| 导入集群/注册 Token/Agent | `pkg/apis/management.cattle.io/v3/cluster_types.go`、`pkg/controllers/management/imported/*`、`pkg/controllers/management/clusterdeploy/*`、`pkg/controllers/dashboard/clusterregistrationtoken/*` |
| 节点/操作 | `pkg/apis/management.cattle.io/v3/machine_types.go`、`pkg/controllers/management/node/*`、`pkg/controllers/managementuser/nodesyncer/*` |
| Project/Namespace/Quota | `authz_types.go`、`resource_quota_types.go`、`pkg/controllers/management/auth/project_cluster/*`、`pkg/controllers/managementuser/resourcequota/*`、`pkg/api/norman/customization/project/*`、`pkg/api/norman/customization/namespace/*` |
| Workload | `pkg/apis/project.cattle.io/v3/types.go`、`pkg/api/norman/store/workload/*`、`pkg/controllers/managementagent/workload/*` |
| 应用/Helm/Catalog | `pkg/apis/catalog.cattle.io/v1/*`、`pkg/catalogv2/*`、`pkg/controllers/dashboard/helm/*`、`pkg/api/steve/catalog/*` |
| Fleet | `pkg/controllers/provisioningv2/fleetcluster/*`、`pkg/controllers/dashboard/fleetcharts/*`、`pkg/fleet/*` |
| 全局设置/Feature | `pkg/settings/*`、`pkg/features/*`、`pkg/controllers/management/settings/*`、`pkg/apis/management.cattle.io/v3/global_types.go` |
| 安全/扫描/Pod Security | `pkg/apis/management.cattle.io/v3/cluster_scan_types.go`、`pod_security_types.go`、`pkg/controllers/management/importedclusterversionmanagement/*` 等 |
| 审计/权限代理 | `pkg/auth/audit/*`、`pkg/auth/webhook/*`、`pkg/api/steve/proxy/*`、`pkg/api/steve/disallow/*` |
| 集群 Shell | `pkg/api/steve/clusters/shell.go` |
| Support Bundle | `pkg/api/steve/supportconfigs/*` |

## 4. 差距矩阵

> 说明：`partial` 表示已有真实闭环的一部分；`different` 表示已有能力但关键业务语义与 Rancher 不同；`missing` 表示缺失；`custom-only` 表示 Rancher 没有而 Kcloude 保留；`not-applicable` 表示已确认不纳入。

### 4.1 认证、用户与 Token

| ID | Rancher 能力 | Rancher 依据 | Kcloude 现状与依据 | 状态 | 目标与建议 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| A01 | 本地用户 CRUD、禁用/启用、重置密码 | `authn_types.go`、`auth/providers/local`、`controllers/management/auth/user.go` | 已实现 bcrypt 用户、禁用/启用、重置密码、管理员保护；`kcloude-auth/cmd/server/main.go` | partial | 补齐 Rancher 用户字段/状态/属性，删除仅靠角色名约定，接入 RBAC | P1 |
| A02 | UserAttribute、额外属性、用户关系 | `authn_types.go`、`controllers/management/auth/user_attribute_handler.go` | 无独立用户属性/关系模型 | missing | 增加用户属性、Provider principal 关联、组关系；保留管理员保护 | P1 |
| A03 | 用户偏好/自定义显示信息 | `user_types.go`、`pkg/api/steve/userpreferences/*` | 只有个人资料表单，无 Rancher preference | partial | 增加用户偏好对象与前端个人中心（表格偏好、语言等按 Rancher 语义） | P1 |
| A04 | 全部认证 Provider（local、AD、Azure AD、OpenLDAP、FreeIPA、Ping、ADFS、Keycloak SAML、Okta、Shibboleth、Google、OIDC、Keycloak OIDC、Generic OIDC、GitHub） | `pkg/auth/providers/providers.go`、`pkg/auth/data/authconfig_data.go` | 已实现 15 个 Provider 配置目录、OAuth2/OIDC/LDAP/AD/SAML真实流程；本地测试 IdP 端到端覆盖全部 15 个 Provider 的登录、回调、组同步与注销 | implemented | 生产环境按实际厂商 IdP 凭据做部署验收 | P1
| A05 | Auth Provider 启用/停用、测试连接、配置校验、注销全部会话 | `pkg/auth/providers/*`、`pkg/controllers/management/auth/auth_config.go` | 已实现 Provider CRUD、密钥加密/脱敏、连接测试、启停和平台会话注销；五个 SAML Provider 支持 SLO 请求/签名响应校验/强制 SLO/防重放与跳转，其他 Provider 按 Rancher 语义注销平台会话 | implemented | 持续补各厂商真实 IdP 的 SLO 兼容性回归 | P1 |
| A06 | Principal/Group 搜索、组同步、组成员关系、Provider 刷新 | `pkg/auth/principals/*`、`pkg/auth/providerrefresh/*`、`authn_types.go` | 已实现 principals/groups/group-members 表、全 Provider 组同步、Principal 搜索、LDAP/AD 与 OAuth/OIDC 手工/周期刷新；组可绑定 RBAC | partial | 增加 refresh token 持久化和真实 IdP 组变更验收 | P1 |
| A07 | Session Token、登录态、登出、Token 失效 | `authn_types.go` Token、`pkg/auth/tokens/manager.go` | JWT 登录、logout 通过 `tokenVersion` 失效；`kcloude-auth/internal/rpc/handler.go` | partial | 增加与 Rancher 等价的 token 元数据/撤销/会话语义，JWT 可继续作为传输实现 | P1 |
| A08 | API Token（用户绑定、TTL、描述、scope/权限控制） | `authn_types.go` Token、`pkg/auth/tokens/api.go` | `system_token_secrets` 已实现 `km_` Token 与哈希，但 scope 仍按角色名约定 | different | Token 必须绑定用户/角色和过期策略，接入真实 RBAC；管理员 Token 创建/吊销保留 | P1 |
| A09 | Token 过期、清理、吊销与审计 | `pkg/auth/tokens/purge_daemon.go`、`tokens/*` | 校验时检查过期/吊销；无 Rancher Token 清理守护和完整审计语义 | partial | 补齐过期清理任务、撤销事件、用户/管理员操作限制 | P1 |
| A10 | Rancher 源码无 MFA；Kcloude 已支持 TOTP、管理员重置、平台强制绑定 | Rancher 源码无对应类型（P0 检索未发现） | `kcloude-auth` + `Settings.jsx` 已实现真实 TOTP 和强制绑定 | custom-only | 保留；P1 与 RBAC/用户模型整合，不能因对齐 Rancher 删除 | P1 |

### 4.2 RBAC 与权限

| ID | Rancher 能力 | Rancher 依据 | Kcloude 现状与依据 | 状态 | 目标与建议 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| B01 | RoleTemplate：cluster/project context、规则、继承、Builtin、Administrative | `authz_types.go`、`pkg/data/management/role_data.go`、`controllers/management/auth/roletemplates/*` | `security_roles` 只有名称、描述、人数，角色名用于约定授权 | different | 建模 `role_templates`（context、rules、inherited、builtin、locked）并替换角色名判断 | P1 |
| B02 | Rancher 默认角色语义：cluster-owner/member、project-owner/member、read-only、global admin | `role_data.go`、`controllers/management/auth/roletemplates/common.go` | `platform-admin/admin/developer/viewer` + 自定义名称包含模块别名 | different | 以 Rancher 内置角色和继承关系为准；Kcloude 角色可做兼容映射但不能再作为安全边界 | P1 |
| B03 | GlobalRole / GlobalRoleBinding | `authz_types.go`、`controllers/management/auth/globalroles/*` | 无 GlobalRole/Binding | missing | 新增全局角色与绑定，支持用户/组主体、默认新用户角色 | P1 |
| B04 | ClusterRoleTemplateBinding、集群成员管理 | `authz_types.go`、`controllers/management/auth/crtb_handler.go` | 已实现 CRTB CRUD、用户/组主体、权限计算和下游 ClusterRoleBinding 同步 | partial | 支持变更同步、CRTB 列表详情和内置角色映射文档 | P2
| B05 | ProjectRoleTemplateBinding、项目成员管理 | `authz_types.go`、`controllers/management/auth/prtb_handler.go` | 无 ProjectRoleTemplateBinding | missing | 新增 PRTB；项目成员按角色模板和 Project 作用域授权 | P1 |
| B06 | 权限同步到下游 K8s，使用用户身份/impersonation 执行操作 | `pkg/auth/requests/impersonate.go`、`pkg/auth/webhook/*`、`controllers/managementuser/rbac/*` | 已同步内置 Cluster/Project 角色到下游 ClusterRoleBinding/RoleBinding；Workload/Network/Storage/Config/Delivery 写操作、日志/事件读取和节点 cordon/uncordon/drain 已按用户/组执行 K8s impersonation；`nodes-manage`/`nodes-view` 自动维护下游 ClusterRole | partial | 补全其余自定义 RoleTemplate 的下游 RBAC 权限矩阵 | P3 |
| B07 | 用户/组主体绑定、服务账号绑定、Fleet Workspace 权限 | `authz_types.go`、`controllers/management/auth/globalroles/*` | 只支持用户名字符串，无 Group principal | missing | RBAC 主体统一为 user/group/serviceaccount principal；Fleet 权限在 P4 接入 | P1 |
| B08 | 至少保留管理员、内置角色/管理员账号保护 | `role_data.go`、`controllers/management/auth/*` | Kcloude 有 admin 不可删/不可禁用/至少一个管理员等保护 | partial | 保留保护，升级为角色/RBAC 校验，避免单点绕权 | P1 |

### 4.3 租户、Project、Namespace 与配额

| ID | Rancher 能力 | Rancher 依据 | Kcloude 现状与依据 | 状态 | 目标与建议 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| C01 | Project 是集群内命名空间组；Kcloude 租户直接映射为 Project | `authz_types.go` Project/ProjectSpec | 已实现多集群租户物化为 `security_projects`；每个绑定集群生成同 code Project，支持负责人/状态/展示名 | partial | 以租户 code 作为 Project 标识，落 Rancher Project 语义；需确认多集群租户的 materialization 方式（见第 7 节） | P1 |
| C02 | Project 生命周期、默认项目、system project、创建者自动 owner | `controllers/management/auth/project_cluster/project_handler.go`、`controllers/management/cluster/*` | 已按导入集群创建 Default/System Project；创建者/租户 owner 自动获得 project-owner；内置 Project 禁止删除；`default` 与 `systemNamespaces` 自动归属，显式归属不覆盖；持久化命名空间归属与创建者/初始角色条件 | partial | 补全其余 Rancher 生命周期条件、跨服务事务一致性与异常恢复 | P1/P3 |
| C03 | Namespace 列表/创建/删除及 K8s 资源同步 | `pkg/api/norman/customization/namespace/*`、`pkg/controllers/managementuser/nslabels/*` | 已实现 Project Namespace 绑定、真实创建/标记 `field.cattle.io/projectId`；创建/移动/解除绑定会即时同步下游 RBAC/Quota | partial | 补充独立 Namespace CRUD 和资源冲突检测；保持现有绑定路径 | P1/P3 |
| C04 | Namespace 归属/移动到 Project | `pkg/api/norman/customization/project/*`、Project condition | 已实现 cluster+namespace 唯一 Project 归属与真实 Rancher 标签注解；支持移动到其他 Project/解除归属，校验源与目标权限、拒绝有总配额目标 Project，并同步 RBAC/配额与前端操作 | implemented | 持续补并发冲突与资源一致性测试 | P3 |
| C05 | Project 成员与项目角色 | ProjectRoleTemplateBinding | 已实现 PRTB CRUD、用户/组主体、Project 权限计算和下游 RoleBinding 同步 | partial | 支持变更同步/批量成员管理和角色继承测试 | P3
| C06 | Project ResourceQuota（项目总量/已用） | `resource_quota_types.go`、`pkg/controllers/managementuser/resourcequota/*` | 已按 Rancher 语义落地：Project 总配额存 `resourceQuota.limit/usedLimit`，Namespace 显式/默认配额受总量校验，`usedLimit` 汇总有效 Namespace 配额 | partial | 接入真实资源用量/条件状态并补并发锁细节 | P3 |
| C07 | Namespace 默认配额、容器默认 LimitRange | `ProjectSpec.NamespaceDefaultResourceQuota`、`ContainerDefaultResourceLimit` | 已支持 Project 默认 Namespace Quota、显式 Namespace Quota、容器默认 LimitRange 及 K8s 下发/清理；explicit 优先 | partial | 补齐与 Rancher 请求配额合并、状态条件与并发锁细节 | P3
| C08 | Project NetworkPolicy/默认网络策略 | `network_policy_types.go`、`pkg/controllers/managementuser/networkpolicy/*` | 已实现 Project Namespace 的 `np-default`（普通 Project）与 `np-default-allow-all`（System Project），接入创建/解绑/reconcile 并保留用户自定义策略；OrbStack 已验证同 Project 流量放行、外部 Namespace 流量被拒及解绑清理 | implemented | 持续补更复杂 namespaceSelector/端口规则的 UI 展示 | P3 |

### 4.4 导入集群与集群管理

| ID | Rancher 能力 | Rancher 依据 | Kcloude 现状与依据 | 状态 | 目标与建议 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| D01 | 导入已有集群：创建 cluster + Registration Token + Agent 注册流程 | `cluster_types.go` ClusterRegistrationToken、`controllers/management/imported/*`、`clusterdeploy/*` | 已实现 `POST /api/cluster/import` 创建 Pending 集群、稳定 `clusterId`、一次性注册 Token、manifest 与 Agent 注册/连接；保留 `import-kubeconfig` 兼容入口 | implemented | 持续回归；生产必须启用 HTTPS/WSS | P2 |
| D02 | Registration command / manifest / token 过期与重置 | `ClusterRegistrationTokenSpec/Status`、`controllers/dashboard/clusterregistrationtoken/*` | 已实现哈希存储、1 分钟–7 天 TTL、一次性消费、重置/吊销、manifest 无缓存公开下载及重置时断开旧 Agent；`cluster_registration_tokens` | implemented | 审计事件归入 P7 统一审计覆盖 | P2 |
| D03 | Cluster Agent 部署、连接、心跳、版本、断线状态 | `clusterdeploy/*`、`clusterconnected/*`、`clusterstatus/*` | 已实现轻量 Go Agent、出站 WebSocket + yamux、并发/流/取消、2→5→15→30 秒重连、15 秒心跳、45 秒超时、最新连接替换旧连接、Agent 与集群服务重启自动恢复 | implemented | 单活服务模型；多实例 peer routing 留待高可用设计 | P2 |
| D04 | 集群列表、详情、状态、版本、资源容量/请求量 | `cluster_types.go ClusterStatus`、`clusterstats/*` | 已持久化 Ready/AgentConnected/Upgraded 条件、心跳/版本/能力；Agent SharedInformer 事件约 2 秒 debounce 触发同步，保留 5 分钟补偿；集群详情页展示状态、心跳与条件 | implemented | 持续补组件级状态 | P2 |
| D05 | 按用户生成 kubeconfig / 集群访问凭证绑定用户 token | `GenerateKubeConfigOutput`、`clusterregistrationtokens/*`、`pkg/provisioningv2/kubeconfig/*` | 已实现平台代理 kubeconfig，Token 绑定真实用户+单集群、哈希存储、30/90 天 TTL、实时 RBAC/禁用检查、下游 impersonation、即时吊销与脱敏列表 | implemented | 生产需 HTTPS PUBLIC_URL；私有 CA 可用 `KCLOUDE_KUBECONFIG_CA_FILE` | P2 |
| D06 | 集群成员与 CRTB 管理 | authz_types.go、`controllers/management/auth/crtb_handler.go` | 首次注册创建 `cluster-owner`；详情页列出/增删 CRTB；离线创建先持久化为 Pending，恢复后 reconcile 为 Active；离线删除持久化 `security_rbac_cleanup_tasks` 并由 reconcile 幂等补删下游 RBAC | implemented | 持续补组 Principal 场景真实集群回归 | P1/P2 |
| D07 | 集群断开、删除、Agent/资源清理、级联清理 | `controllers/management/clustergc/*`、remove controllers | Agent 断开自动标记 Disconnected；删除重试 3 次清理下游模块、撤销注册/kubeconfig Token、删除 `kcloude-system` Namespace 与 Agent ClusterRoleBinding；失败继续平台清理并写 `cluster_ops` 警告 | implemented | 不可达模块清理告警保留供运维追踪 | P2 |
| D08 | 节点同步、容量、状态、条件、污点、标签 | `machine_types.go`、`controllers/managementuser/nodesyncer/*` | Agent informer 实时触发节点/资源同步；节点数据展示容量、状态、标签、注解与污点并保留完整列表字段 | implemented | 组件级容量趋势在 P5 监控补强 | P2 |
| D09 | 节点 cordon / uncordon / drain | `controllers/management/node/*`、`pkg/api/norman/customization/node/*` | `cordon/uncordon/drain` 真实写 K8s 并 impersonation；drain 支持忽略 DaemonSet、emptyDir、force、timeout 参数，PDB 429/冲突退避并返回 blockedReasons/remaining/lines | implemented | 真实集群仍应避免对控制面做破坏性 drain | P2 |
| D10 | 节点 taint/label/annotation 管理、节点驱逐反馈 | `pkg/api/norman/customization/node/*`、`machine_types.go` | 已实现 `metadata` 动作真实更新 Node labels/annotations/taints，支持删除键与完整 taint 替换，冲突重试，前端提供 JSON 编辑与 drain 结果反馈 | implemented | 按下游 RBAC 权限拒绝越权操作 | P2 |
| D11 | 导入集群的 Kubernetes 版本/Agent 升级管理 | `controllers/management/importedclusterversionmanagement/*`、`controllers/capr/*` | Agent 可通过隧道滚动升级 Deployment 镜像；K3s/RKE2 生成 Rancher 兼容 master/worker Plan 并维护 Rolling/Completed/Failed；未装 SUC 明确拒绝；OrbStack 返回不支持边界 | implemented | K3s/RKE2 真实升级需对应发行版测试集群 | P2 |
| D12 | 集群 API 代理与 kubectl Shell | `pkg/api/steve/proxy/*`、`pkg/api/steve/clusters/shell.go` | 已实现 `/k8s/clusters/{clusterId}/*` 平台代理（logs/exec/attach/port-forward/SPDY/WS）与 60 秒一次性 shell ticket；Agent 仅执行 kubectl 参数，拒绝 shell 操作符与身份覆盖 | implemented | 代理和 shell 均受网关 RBAC、Token 绑定与下游 impersonation 双重约束 | P2 |
| D13 | RKE2/K3s/EKS/GKE/AKS 创建、Machine Driver、Node Template、Node Pool、Cloud Credential 供给 | `provisioningv2/*`、`controllers/management/{eks,gke,aks,drivers,nodepool,nodetemplate}/*`、`nodeDriver`/`nodeTemplate` 类型 | 不适用（已确认仅导入现有集群） | not-applicable | 不实现，前端不得展示假创建链路 | — |
| D14 | Rancher 自建 RKE 集群的 ETCD 备份/恢复/证书轮换/加密密钥轮换控制器 | `controllers/management/etcdbackup/*`、`apis/rke.cattle.io/v1/etcd.go`、`certificaterotation.go` | 不适用；Kcloude 现有卷快照备份策略保留为 `custom-only` | not-applicable | 对导入集群明确能力边界；不把 RKE 专属动作显示为可用 | — |

### 4.5 工作负载

| ID | Rancher 能力 | Rancher 依据 | Kcloude 现状与依据 | 状态 | 目标与建议 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| E01 | Deployment 全生命周期（创建、编辑、伸缩、重启、回滚、删除、状态） | `project.cattle.io/v3/types.go`、`api/norman/store/workload/*`、`managementagent/workload/*` | 真实 K8s CRUD、scale/restart/rollback/image/logs；创建与“编辑配置”覆盖容器、initContainers、resources、env、ports、probes、ServiceAccount、调度、SecurityContext、volumes、终止宽限期及 strategy/rollingUpdate/minReadySeconds/progressDeadlineSeconds/revisionHistoryLimit；OrbStack 已验证真实写回、保留、清除和策略切换 | implemented | 持续补 Rancher UI 的更多展示字段与回归 | P3 |
| E02 | Pod 日志、事件、终端、重启、删除 | `api/norman/store/pod/*`、`pkg/api/steve/clusters/shell.go` | 日志（container/tail/timestamps/previous/sinceSeconds）、事件、重启、删除已实现；60 秒一次性 ticket + SPDY remotecommand + WebSocket 交互终端，支持多容器选择与切换；cluster 内部代理对 Upgrade 使用 HTTP/1.1 传输；OrbStack 真实执行命令并核对输出 | implemented | 继续补终端会话审计与可选的窗口尺寸/重连体验 | P3 |
| E03 | StatefulSet 全生命周期 | workload store/controller | CRUD、scale/restart、共享高级 PodTemplate、自动 headless Service；新增 podManagementPolicy/updateStrategy/partition/maxUnavailable/revisionHistoryLimit 与多 `volumeClaimTemplates`；OrbStack 已验证双 PVC 模板创建、Binding 和 Pod Running | implemented | ServiceName 目前自动等于 StatefulSet 名；如需自定义可走通用 YAML | P3 |
| E04 | DaemonSet 全生命周期 | workload store/controller | CRUD/restart、共享高级 PodTemplate（nodeSelector/tolerations）、updateStrategy/maxUnavailable/maxSurge/minReadySeconds/revisionHistoryLimit；OrbStack 已验证 RollingUpdate/maxUnavailable 真实写回 | implemented | 前端已提示 maxUnavailable/maxSurge 组合约束，Kubernetes 负责最终校验 | P3 |
| E05 | Job 全生命周期、日志、重跑、删除 | workload store/controller | CRUD、logs/rerun/delete；新增容器/卷/探针/调度高级字段以及 completions/parallelism/backoffLimit/activeDeadlineSeconds/ttlSecondsAfterFinished；OrbStack 已验证 | implemented | 持续补失败 Pod 原因展示 | P3 |
| E06 | CronJob 全生命周期、触发、暂停/恢复 | workload store/controller | CRUD/trigger/toggle、高级 PodTemplate 与 Job 模板字段；新增 concurrencyPolicy/startingDeadlineSeconds/history limits/timeZone/suspend；OrbStack 已验证创建与更新/清除 | implemented | 持续补调度历史可视化 | P3 |
| E07 | ReplicaSet 查看与删除/回滚关联 | workload controller/store | 新增 typed `/api/workload/replicasets` 与 Kcloude 页面：真实 owner/revision/镜像/就绪摘要、详情与删除；OrbStack 已验证 Deployment 控制器重建行为 | implemented | 后续回滚页面直接复用该 typed API | P3 |
| E08 | 工作负载完整 YAML/spec、容器、卷、探针、调度约束 | `pkg/api/norman/customization/workload/*`、`store/workload/*` | 常用容器/initContainers/资源/env/端口/探针/卷/ServiceAccount/调度/安全上下文及控制器级策略已进入结构化表单并由真实 K8s 回填编辑；任意 spec 仍可由通用 YAML/OpenAPI 资源页处理 | implemented | 持续补 Rancher UI 新增字段 | P3 |
| E09 | YAML 编辑、导入、导出、Diff | `pkg/api/norman/customization/yaml/*`、`pkg/api/norman/store/*` | 通用资源页支持多文档 YAML Apply、server-side dry-run、Diff、OpenAPI 发现；typed/workload 写入路径统一受 RBAC、系统 Namespace 与托管策略保护 | implemented | 持续补多文档 OrbStack 验收 | P3 |
| E10 | Watch/实时更新与资源状态同步 | `controllers/managementuser/healthsyncer/*`、`managementagent/*` | Agent informer 覆盖核心 Workload/Network/Config/Storage 资源及新增 PV/SnapshotClass/PDB/LimitRange/ResourceQuota；事件 Hub、一次性 ticket、WebSocket 驱动通用页与 typed 页面刷新，保留定时/手动同步补偿 | partial | 扩展更多 CRD 资源并完成断线重连/高负载验收 | P3 |
| E11 | Helm 应用查看（release、values、history） | `pkg/apis/catalog.cattle.io/v1/helm.go`、`pkg/catalogv2/*` | 可读取 Helm release secret、values、history；`workload/helm.go` | partial | 与 Catalog/Helm 安装链路统一；不要把只读 release 当作完整 Helm App | P4 |

### 4.6 网络、存储与配置

| ID | Rancher 能力 | Rancher 依据 | Kcloude 现状与依据 | 状态 | 目标与建议 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| F01 | Service CRUD 与类型/端口/选择器/状态 | `pkg/api/norman/store/service/*`、`managementagent/*` | 真实 K8s Service CRUD；专属弹窗支持完整 portSpecs（targetPort/nodePort/appProtocol）、流量策略、会话亲和、externalIPs、LoadBalancer ranges/class、IP families/policy 与 Headless 约束；OrbStack 已验证创建和更新 | implemented | 继续补 Service 状态/端点详情展示 | P3 |
| F02 | Ingress CRUD、TLS、路由、控制器状态 | `pkg/api/norman/store/ingress/*`、`managementagent/ingress/*` | 真实 Ingress CRUD、TLS 证书 action；专属弹窗支持多域名/多路径/多后端 rules、多 TLS 与 defaultBackend，并从真实 K8s 对象回填；OrbStack 已验证创建、替换与清空 | implemented | 可继续增加可视化路径/后端构建器与 annotation 专属编辑 | P3 |
| F03 | NetworkPolicy CRUD 与策略可视化 | `controllers/managementuser/networkpolicy/*` | 真实 NetworkPolicy CRUD；专属弹窗从 K8s 回填并编辑完整 Ingress/Egress 规则（pod/namespace selector、ipBlock、port/endPort）与 policyTypes；空规则默认拒绝要求确认；OrbStack 已验证 | implemented | 可继续增加可视化规则构建器降低 JSON 编辑成本 | P3 |
| F04 | Endpoints / DNS / Service 关联 | `controllers/managementagent/endpoints/*`、`dnsrecord/*` | 有 `kubeEndpoint` 类型但无独立资源/API/UI | missing | 增加 Endpoints/DNS 关联详情或资源视图，保持按需只读 | P3 |
| F05 | Ingress Controller 状态/地址 | dashboard/management 相关控制器 | `/api/network/controllers` 已读取真实 IngressClass、Ingress status 与 LoadBalancer Service，不再从 MySQL 反推 | implemented | 持续补多控制器与私网地址场景 | P3 |
| F06 | Istio / Service Mesh 集成 | Rancher `rancher-istio` chart/feature 相关源码，`pkg/features/feature.go` | 无 | missing | 外部接入 Istio chart/feature；根据依赖状态启停，并纳入 Rancher 等价导航/权限 | P4/P5 |
| F07 | PVC CRUD、扩容、绑定、状态 | `kubectl`/K8s resource；Rancher storage 视图 | PVC 真实创建/更新/删除/expand；`storage/k8s.go` | partial | 补齐完整 PVC spec（accessModes、datasource、volumeMode、selector）、项目和配额校验 | P3 |
| F08 | PV 查看/生命周期、绑定关系 | Rancher Kubernetes resource/store | 新增 typed `/api/storage/persistent-volumes` 与 PV 专属页面：真实状态/容量/访问模式/绑定 PVC/StorageClass/回收策略/卷来源、详情、编辑/删除；OrbStack 已验证完整 CRUD 与 kubectl 一致 | implemented | 持续补绑定/回收状态事件 | P3 |
| F09 | StorageClass CRUD、默认类切换、扩展策略 | `pkg/api/norman/store/storageclass/*` | 已实现参数/回收策略/绑定模式/默认类/扩容开关；`storage/k8s.go` | partial | 补齐 provisioner 参数/卷绑定模式校验，关联 Longhorn/CSI 状态 | P3 |
| F10 | VolumeSnapshot 创建/恢复/删除与状态 | K8s snapshot CRD、Longhorn/CSI | 已实现真实 VolumeSnapshot 创建/delete/restore、SnapshotClass 自动/显式选择、列表状态与源 PVC/class 同步、恢复继承源 PVC 配置、Content 清理；使用官方 hostpath CSI + external-snapshotter 在 OrbStack 完成写入文件→Ready→恢复→读回文件→删除全链路真实 E2E | implemented | Longhorn 真实分布式环境另验；继续补超时/错误详情与备份策略统一 | P3 |
| F11 | ConfigMap CRUD、数据查看、Diff | `pkg/api/norman/customization/*`、K8s core | 真实 ConfigMap CRUD/data/diff；支持 data、Base64 binaryData、immutable 创建/编辑/列表同步，immutable 后禁止内容修改或解锁；修复 data 动作读取；OrbStack 已验证 | implemented | 继续补 ConfigMap 到 Pod/Volume 的引用关系展示 | P3 |
| F12 | Secret CRUD、类型、脱敏、Secret 值查看 | `pkg/api/norman/store/secret/*`、`customization/secret/*` | 真实 Secret CRUD、values action（返回明文、type、immutable，已修复 Hidden 过滤）、immutable 锁定、Pod/Workload/ServiceAccount/Ingress 引用扫描；列表/通用资源持续脱敏，网关限制明文读取权限；OrbStack 已验证 | implemented | 继续保持敏感值只写/按权限读取并扩展更多引用来源 | P3 |
| F13 | HPA 管理与状态 | `pkg/api/norman/store/hpa/*` | 真实 HPA CRUD、evaluate 与本地自动评估循环；`config/main.go` | implemented | 接入 RBAC、Project 配额和 Metrics 依赖，保留 Kcloude 自动评估增强但记录来源 | P3 |
| F14 | PDB、LimitRange、ResourceQuota、CRD/自定义资源动态视图 | Rancher dynamic schema/Steve generic resources | 新增 PDB/LimitRange/ResourceQuota typed API、摘要与“策略与配额”页面；新增 Discovery/OpenAPI/通用 CRUD/多文档 YAML/事件资源浏览器；托管 Project 策略在 typed、通用 API 与 YAML 入口统一拦截；OrbStack 已验证 CRUD 与防绕过 | implemented | 持续补复杂准入策略的专属可视化 | P3 |
| F15 | ServiceAccount、Certificate、Registry/DockerCredential、SSH/BasicAuth 等 Project 资源 | `pkg/apis/project.cattle.io/v3/types.go`、相关 stores | 已实现 Project 凭据 API/页面：ServiceAccount TokenRequest、TLS Certificate、Registry Credential、BasicAuth、SSHAuth；新增凭据轮换入口与 immutable 保护，Secret 值只写/脱敏并解析证书/SSH 摘要；OrbStack 已验证 BasicAuth 轮换与 immutable 拒绝 | implemented | 可将凭据引用关系复用到 Project 凭据详情 | P3 |

### 4.7 应用、Helm 与 GitOps

| ID | Rancher 能力 | Rancher 依据 | Kcloude 现状与依据 | 状态 | 目标与建议 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| G01 | Catalog/ClusterRepo：HTTP/OCI/Git 仓库、index、refresh、错误状态 | `pkg/apis/catalog.cattle.io/v1/types.go`、`pkg/catalogv2/*`、`controllers/dashboard/helm/*` | 已实现全局 `workload_catalog_repos`：HTTP/HTTPS、OCI 单仓库/Registry 根枚举、Git `index.yaml` 或目录扫描；支持 Basic/SSH 凭据加密、CA/TLS 选项、错误状态、refresh、受保护图标代理、values schema/README/questions；OrbStack 四类仓库均真实刷新并读取 Chart 归档 | complete | 与 Fleet/自动刷新调度整合时可复用 Catalog 状态 | P4 |
| G02 | Helm App 安装、升级、回滚、卸载、失败状态 | `pkg/apis/catalog.cattle.io/v1/helm.go`、`pkg/catalogv2/helmop/*`、`api/steve/catalog/*` | 已接入 Helm SDK v3.22.2 真实生命周期及 `workload_helm_operations` 异步队列：install/upgrade/rollback/uninstall、进度/日志/错误/结果、失败重试、审计、真实 Release Secret、values/reuse-values、chartSource 同步；后台保留用户身份并继续 Kubernetes impersonation。OrbStack 已验证 OCI→Git→回滚→HTTP reuse-values→卸载、失败重试、受限 Developer downstream RBAC 拒绝及审计 | complete | Rancher 的独立 Helm operation Pod 模型由进程内队列等价承载；Fleet 独立在 G03 | P4 |
| G03 | Fleet：GitRepo、Bundle、BundleDeployment、ClusterGroup、Target/集群组、drift、同步状态 | `pkg/controllers/provisioningv2/fleetcluster/*`、`fleetcharts/*`、Fleet CRD | 新增 `kcloude-fleet` 与 `fleet_settings`：真实安装 Rancher v2.11 对齐 Fleet chart/CRD；提供 Workspace、GitRepo、Bundle、BundleDeployment、Cluster、ClusterGroup API 与 Kcloude UI；支持目标集群注册/移除、force sync、pause/resume、drift 检测与 correct-drift、失败诊断；`inheritedFleetWorkspacePermissions` 映射为真实 Workspace RoleBinding，`fleet-local` 保留保护。OrbStack 完成同步、自动更新、暂停/恢复、漂移纠正、错误恢复、RBAC、卸载全链路验证 | complete | 多集群真实注册使用同一 Fleet Cluster/Secret 接口；单机验收仅覆盖本地目标 | P4 |
| G04 | Kcloude 自定义 GitOps（repo/path/cluster diff/sync/rollback，本地 Git 允许） | Rancher Fleet 不等价于此自定义模型 | 已有真实 git materialize/apply/prune/diff/rollback/auto-sync；`delivery/gitops.go` | custom-only | 保留；UI/菜单已标注“Kcloude GitOps（自有）”，与 Fleet 多集群 GitOps 明确分离 | — |
| G05 | Kcloude 发布管理（发布记录、reconcile、回滚、暂停、日志） | Rancher 无同名记录模型 | 已有真实 Deployment 回滚/暂停/状态 reconcile 与发布台账；`delivery/*` | custom-only | 保留；UI/菜单已标注“Kcloude 发布（自有）”，不属于 Rancher Fleet | — |
| G06 | Rancher UI Plugin/NavLink 扩展机制 | `pkg/apis/catalog.cattle.io/v1/plugin.go`、`ui.cattle.io/v1/types.go` | Kcloude 使用自研 React 页面/菜单 | not-applicable | 不复刻 Rancher UI 插件体系；Kcloude 插件机制如有需求单独设计 | — |

### 4.8 可观测性

| ID | Rancher 能力 | Rancher 依据 | Kcloude 现状与依据 | 状态 | 目标与建议 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| H01 | Rancher Monitoring（Prometheus + Grafana + exporters）部署/配置/状态 | Rancher system charts/monitoring chart、dashboard 集成；`pkg/controllers/dashboard/*` | 仅配置 `PROMETHEUS_URL` 用于告警评估，无监控栈安装/状态管理 | missing | 真实部署/接入 Prometheus+Grafana，显示组件状态、数据源、权限；使用 Kcloude 自有监控页面 | P5 |
| H02 | 指标查询与时间序列 | Prometheus 集成 | 网关 `/api/overview/metrics` 只有网关 QPS/P99 与节点汇总；业务指标未接入 | partial | 增加 Prometheus 查询 API（query/range）、集群/标签过滤、RBAC、前端趋势图和命名空间/工作负载指标 | P5 |
| H03 | 集群/项目/工作负载监控 Dashboard | Rancher monitoring UI | 只有概览和节点平均水位，无 Grafana/多维度监控 | partial | 自有 Kcloude 风格 Dashboard，支持 CPU/内存/磁盘/网络/API/工作负载/命名空间维度 | P5 |
| H04 | 告警规则、PromQL 测试、周期评估、生命周期 | Alertmanager/PrometheusRule 集成 | 已有 `alert-rules` CRUD、Prometheus 自动评估、test/silence；`observability/*` | partial | 对齐 PrometheusRule/AlertmanagerConfig 语义，保留自定义规则；规则同步到 K8s 并记录评估状态 | P5 |
| H05 | Alertmanager Receiver/Notifier、路由、静默、恢复 | Alertmanager 配置与 Rancher monitoring | 告警事件有本地 ack/一小时 silence，无 Alertmanager receiver/route/silence 对象 | missing | 接入 Alertmanager API/CRD，增加 Receiver/Route/Silence 管理，恢复事件与通知确认 | P5 |
| H06 | 告警事件查询、确认、静默、关联日志 | Rancher monitoring/alerting 交互 | alert-events 有列表/ack/silence/related-logs；数据主要本地 DB/Kafka | partial | 以 Alertmanager/Prometheus 为源或双写，事件生命周期/恢复闭环与 RBAC | P5 |
| H07 | 多通知渠道（Email/Webhook/Slack/PagerDuty/WeCom/SMS 等，以 Rancher/Alertmanager 支持为准） | Alertmanager notifier/Receiver、外部渠道 | 已实现邮件/Webhook/企业微信真实发送，短信返回未配置；`system/notify.go` | partial | 扩展 Alertmanager 支持的渠道，真实发送测试，密钥脱敏与审计 | P5 |
| H08 | Logging：Fluent Bit/Fluentd、Flow/ClusterFlow、Output/ClusterOutput | Rancher logging chart/CRD 集成 | 无 Logging Operator/Flow/Output 模型 | missing | 接入 Logging Operator 或等价采集链路，支持 Flow/Output CRUD、启停、状态 | P5 |
| H09 | 日志采集、Kafka/ES/MySQL 查询、过滤/分页/时间范围 | Rancher logging 查询/外部日志系统 | 原生 Kafka consumer 写入 `observability_logs` + ES 查询回退 MySQL；无 K8s 日志采集器 | partial | 由 Fluent Bit/Logging 采集 Pod 日志进 Kafka/ES；保留 MySQL 回退与搜索排序 | P5 |
| H10 | 集群事件中心/资源事件流 | Rancher/K8s Events | 只有 Pod events 和告警事件，无全局/集群事件中心 | missing | 增加 K8s Events watcher、事件筛选/搜索/保留策略，关联工作负载/节点 | P5 |

### 4.9 运维与安全

| ID | Rancher 能力 | Rancher 依据 | Kcloude 现状与依据 | 状态 | 目标与建议 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| I01 | Rancher Backup / Velero / 快照恢复集成 | Rancher backup chart/CRD、外部 Velero | 只有 Kcloude 卷快照备份策略与巡检；无 Velero 资源/调度 | missing | 接入 Velero（或兼容备份组件），实现 Backup/Restore/Schedule/状态，使用真实集群测试 | P6 |
| I02 | CIS Benchmark / ClusterScan | `cluster_scan_types.go`、Rancher CIS chart | Kcloude 有自定义安全扫描项与结果，但规则/输出并非 Rancher CIS | partial | 接入 CIS Benchmark/ClusterScan 结果与报告，保留 Kcloude 自定义扫描扩展 | P6 |
| I03 | Pod Security Admission configuration template | `pod_security_types.go`、PSA 控制器/模板 | 无 PSA 模板与 namespace 绑定 | missing | 增加 PSA 配置模板与 Namespace 绑定，按 Rancher 语义校验/展示违规 | P6 |
| I04 | Kcloude 自定义安全扫描（节点/配置/证书等规则） | Rancher 无完全同名实现 | `kcloude-auth/cmd/server/scan.go`、`security_checks` | custom-only | 保留；与 CIS 结果分开展示或合并视图并防止混淆 | P6 |
| I05 | Kcloude 卷快照备份策略、保留/恢复、定时调度 | Rancher 的 RKE ETCD 备份不等价 | `ops/backup.go`、`scheduler.go` 已实现真实 VolumeSnapshot 备份/恢复 | custom-only | 保留并补强；P2/P3 的 RBAC/项目权限接入后限制范围 | P6 |
| I06 | Kcloude 巡检任务/定时调度/明细报告 | Rancher 无同名巡检 | `ops/inspect.go` 已实现真实 K8s 检查与调度 | custom-only | 保留；与事件/告警/审计联动，确保不伪造执行结果 | P6 |

### 4.10 系统设置与平台能力

| ID | Rancher 能力 | Rancher 依据 | Kcloude 现状与依据 | 状态 | 目标与建议 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| J01 | Global Settings 完整目录与语义 | `pkg/settings/setting.go`、`controllers/management/settings/*`、`global_types.go` | 只有一组自定义设置（platformName、defaultCluster、sessionTimeout、auditRetention、autoRefresh、passwordPolicy、mfa、oidc/ldap/saml、通知、API Token、license 等） | partial | P0 后按 Rancher setting 列表逐项提取；保留 Kcloude 自有设置，Rancher 同名项按其语义实现并文档化 | P7 |
| J02 | Feature Flag 启停与依赖约束 | `pkg/features/feature.go`、`controllers/management/feature/*` | 无全局 Feature Flag 模型 | missing | 增加 Feature 设置/状态、依赖校验、UI 禁用/提示、后端拒绝未启用功能 | P7 |
| J03 | 设置真正生效：sessionTimeout、密码策略、默认集群、自动刷新、审计留存等 | `pkg/settings/*`、auth/token/settings 控制器 | 部分已消费：sessionTimeout、passwordPolicy、MFA、auditRetention、defaultCluster、autoRefresh；OIDC/LDAP/SAML/OPA 仅为禁用占位 | partial | 逐项建立“设置键 → 消费方 → 测试”表；未消费项要么实现，要么移除/标注 | P7 |
| J04 | Branding/平台名称/UI 自定义 | Rancher settings/branding 相关设置 | platformName 设置已存在，页面标题/品牌是否全链路使用需验证；Kcloude 前端可保持自有风格 | partial | 统一品牌配置注入（页面标题、Logo/文案如需要），不复制 Rancher UI | P7 |
| J05 | API Server/Rancher 操作审计、审计查询 | `pkg/auth/audit/*`、Rancher audit settings | 网关写 `security_audit_logs`、Kafka 异步、ES 检索/回填、MySQL 回退；`auth/internal/rpc` | partial | 对齐 Rancher 审计字段/动作/敏感读规则，接入 RBAC 与保留/转发策略；明确与 K8s audit 的边界 | P7 |
| J06 | 审计转发（Webhook/Syslog/Kafka/SIEM 等） | `pkg/auth/audit/logwriter.go`、audit settings | `audit_forward.go` 已支持 Kafka/Webhook/Syslog（UDP），配置来自系统设置 | partial | 完善 TCP Syslog/重试/失败队列/指标与 UI 配置，测试真实接收端 | P7 |
| J07 | License/授权校验与功能限制 | Rancher CSP/license 相关机制（非 Kcloude 同名） | Kcloude 有 license 设置、到期门禁、节点/用户/功能字段；`system/main.go`、`gateway/license.go` | custom-only | 保留并按 Kcloude 商业授权语义完善，不影响 Rancher 对齐的其他功能 | P7 |
| J08 | Support Bundle / supportconfig 生成 | `pkg/api/steve/supportconfigs/*` | 无 | missing | 增加支持包生成/下载（含脱敏配置、日志、状态摘要）与权限控制 | P7 |
| J09 | DynamicSchema/发现 API、CRD 动态资源浏览 | `pkg/apis/management.cattle.io/v3/schema_types.go`、`api/steve/*` | 无 DynamicSchema/通用发现；只有固定资源和 YAML apply | missing | 增加 K8s discovery/CRD schema、通用资源列表/详情/YAML 编辑，前端按 Kcloude 风格实现 | P3/P7 |
| J10 | UI Plugin/NavLink | `pkg/apis/catalog.cattle.io/v1/plugin.go`、`ui.cattle.io/v1/types.go` | Kcloude 前端不使用 Rancher 插件体系 | not-applicable | 不复制；如 Kcloude 需要扩展机制另行设计 | — |

### 4.11 Kcloude 独有功能

| ID | Kcloude 独有能力 | 现状与依据 | 状态 | 处理原则 | 阶段 |
| --- | --- | --- | --- | --- | --- |
| K01 | 成本计量、成本行、账单 | `kcloude-operation/cmd/server/metering.go`、`main.go` 已实现真实计量估算与 CRUD | custom-only | 保留；Project/RBAC 已在平台层过滤，后续接入审计和更细计费维度 | P7 |
| K02 | 发票申请 | `kcloude-operation` 发票 CRUD/applyInvoice | custom-only | 保留；属于 Kcloude 业务，不做 Rancher 等价改造 | P7 |
| K03 | 工单支持 | `kcloude-operation` 工单 CRUD/close | custom-only | 保留；接入 RBAC/审计 | P7 |

## 5. 当前主要缺口与风险

### 5.1 安全与业务语义风险（高）

1. **当前权限与 Rancher 不一致**：自定义角色名包含模块名即可写，与 Rancher RoleTemplate/Binding 完全不同。
2. **下游 K8s RBAC 未按用户执行**：Kcloude 后端使用平台保存的 kubeconfig 执行操作，需补 impersonation 或权限同步，否则具备前端权限的用户可能绕过下游 K8s RBAC。
3. **多租户目前只是登记**：`security_tenants.namespaces` 是字符串字段，未创建 Rancher Project，也不强制 namespace 归属和配额。
4. **SSO 仅是禁用开关**：`oidc/ldap/saml` 只是设置项，不能登录；必须真实接入全部 Provider 并在 UI 隐藏/禁用未配置能力。
5. **Rancher 导入流程不一致**：Kcloude 直连 kubeconfig，缺少 Agent/注册 Token/集群成员模型，不能保持 Rancher 的导入业务生命周期。

### 5.2 功能缺口（中高）

1. Helm Catalog 与 Helm 变更操作缺失；现有 `helm-apps` 只是读取已有 release。
2. Fleet/Catalog/Monitoring/Logging/CIS/Alertmanager 等 Rancher 生态能力未接入真实 CRD/组件。
3. 工作负载/网络/配置创建表单仅支持简化字段，无法覆盖 Rancher 的完整 YAML 与 Kubernetes spec。
4. ReplicaSet、PV、ServiceAccount/Certificate/Registry/BasicAuth/SSH、PDB/LimitRange/ResourceQuota 已有专属页面，但 Workload/Network/Config 的结构化表单仍不等于完整 Kubernetes spec，复杂配置需走通用 YAML 资源页。
5. Agent informer 与事件 WebSocket 已覆盖核心资源，但并非所有 CRD 都支持实时 watch，仍保留定时同步补偿。
6. 集群 Shell、API 代理、通用资源/CRD 浏览已实现；Support Bundle 等运维能力仍在后续阶段。

### 5.3 测试与依赖风险（中）

1. 本地 OrbStack 是单节点集群；可验证导入、RBAC、Workload、Helm、Fleet、监控/日志等主链路，但 Longhorn 等分布式存储能力不一定适用于单节点环境，需用 CSI hostpath/local-path 或明确标注测试替代。
2. 全部认证 Provider 需要对应的测试 IdP/AD/OIDC/SAML 配置；没有真实 IdP 时至少用本地 mock/自签测试服务完成回调/同步测试，并在依赖清单中记录。
3. 当前工作树已有 50+ 个未提交修改；后续必须保留并避免覆盖。

## 6. 建议的目标模型（P1/P2 前置）

### 6.1 租户与 Project 映射建议

Kcloude 的 `security_tenants` 目前是平台级记录，包含 `code`、`clusters`、`namespaces` 等字段；Rancher 的 Project 是**集群内**资源（`Project.spec.clusterName`）。建议：

- 以 Kcloude 租户的 `code` 作为逻辑 Project 标识。
- 当租户只绑定一个集群：直接落为该集群的一个 Project，1:1 映射。
- 当租户绑定多个集群：同一个租户在每个集群各物化一个 Rancher Project（使用同一租户 code），Namespace 归属于所属集群的那个 Project；前端仍展示为一个租户。
- 禁止同一集群内同一 namespace 同时属于多个租户；Project 配额按 Project/Namespace 聚合。

> 该多集群租户物化方式需要在进入 P1 前确认（见第 7 节）。

### 6.2 需要新增/调整的核心实体

- `auth_configs`：Provider 类型、启用状态、加密配置、测试结果/状态。
- `groups` / `group_members` / `principals`：外部 Provider 主体与组成员关系。
- `role_templates`：context、rules、inherited、builtin、locked、displayName。
- `global_roles` / `global_role_bindings`。
- `cluster_role_template_bindings`、`project_role_template_bindings`。
- `projects`（或由 `security_tenants` 迁移扩展）：cluster、displayName、description、quotas、conditions。
- `project_namespaces` / `namespace_quota` / `project_resource_quota`。
- `cluster_registration_tokens`、`cluster_agents`（或等价 Agent 注册/心跳模型）。
- `catalog_repos`、`helm_apps`/`helm_operations`、Fleet 资源映射。
- `monitoring_configs`/`logging_configs`（或通过真实 CRD API 不落本地表，按外部资源统一管理）。

### 6.3 需要保留的 Kcloude 现有能力

- MFA、许可证、密码策略、登录限流、个人资料、MFA 强制绑定。
- 成本/账单/发票/工单/巡检/发布管理。
- 卷快照备份策略与恢复。
- 现有 Kcloude 风格前端和 Ant Design 组件体系。

## 7. P0 待确认事项

### 7.1 租户多集群映射（需要确认）

如 6.1 所述，Rancher Project 是集群级对象，而 Kcloude 现有租户字段允许跨多个集群。请确认采用以下哪种：

1. **推荐**：逻辑租户 1:1 映射到 Project 标识；在租户绑定的每个集群内各物化一个同名 Project，Namespace 归属于对应集群的 Project。
2. 严格限制一个租户只能绑定一个集群，租户与 Project 永远 1:1。
3. 其他约定（请说明）。

### 7.2 认证 Provider 测试资源

实现全部 Provider 时，需要测试用 IDP/AD/LDAP/OIDC/SAML 配置。默认策略：

- 代码、配置模型、回调、同步、测试接口全部实现。
- 没有真实 IdP 的 Provider，使用本地 mock 服务/单元测试验证协议流程。
- 有真实 IdP 时，再在本地 K8s 集群环境做端到端登录测试。

如已有可用测试 IdP，请在进入 P1 前提供 endpoint/配置方式。

### 7.3 本地测试集群的重依赖

OrbStack 单节点适合验证：

- 集群导入/Agent/成员/RBAC；
- Workload/Network/Config/Storage 基础；
- Helm、Fleet、Prometheus、Grafana、Fluent Bit、Velero 的功能链路；
- Kafka/Redis/ES 可与本地 Compose 联调。

Longhorn 在单节点 OrbStack 上可能受 hostPath/iSCSI 等能力限制。默认按“CSI 接口与 Longhorn 兼容，测试环境用可用 CSI/hostpath 驱动验证；Longhorn 真实集群验证列为环境依赖”处理。如要求本机必须跑通 Longhorn，请在 P3/P6 前确认可用存储环境。

## 8. P0 结论

当前 Kcloude 适合继续作为“Kubernetes 管理控制台”演进，但要对齐 Rancher 业务，必须先完成 P1 的 RBAC/Project/认证模型重构，否则在此之上继续堆叠 Helm、Fleet、Monitoring 等功能，会导致权限与资源归属持续偏离 Rancher。

建议顺序保持不变：

1. P1：认证 Provider、RBAC、租户/Project/Namespace/Quota。
2. P2：导入集群注册/Agent、成员与 kubeconfig。
3. P3：K8s 资源面完整化、watch/informer、Project 资源。
4. P4：Helm/Catalog/Fleet 与 Kcloude 自定义 GitOps/发布并存。
5. P5：Monitoring/Alertmanager/Logging/Events。
6. P6：Velero/CIS/PSA/运维与安全。
7. P7：Global Settings/Feature Flags/审计/Support Bundle/清理收尾。

