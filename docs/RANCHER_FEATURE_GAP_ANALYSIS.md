# Kcloude × Rancher v2.11.0 功能差距分析（P0+）

## 0. 说明

- 基准：Rancher tag `v2.11.0`（`4b8ab8c`，2025-03-31），源码 `/Users/atap/Code/project/web/rancher`。
- 外部参考（`/Users/atap/Code/project/web/` 下，只读）：`rancher-webhook` v0.7.0、`rancher-charts` release-v2.11（`93af14d`）、`rancher-backup-restore-operator` v7.0.0、`rancher-cis-operator` v1.4.0、`rancher-dashboard` v2.11.0。
- 本文件是功能矩阵的唯一事实来源；阶段与决策以 `/Users/atap/Code/project/web/计划.md` 为准，进度记录在 `RANCHER_BUSINESS_ALIGNMENT_PLAN.md`。
- 原 101 项矩阵的 ID 全部保留；D13、D14 由 `not-applicable` 改为纳入并拆到 L、M；新增条目沿用各域前缀续编，并新增 L（集群创建）、M（托管集群）、O（集群工具）、P（平台级校验与 API）四个域。
- 列定义：`分类` 为 implemented（已实现）/ partial（部分实现）/ different（业务逻辑不同）/ missing（缺失）/ custom-only（Kcloude 独有）/ not-applicable（不纳入）。`验收` 为 OrbStack（本机真实集群可验）/ 单测 / 单测+未验收（无真实环境）/ —。
- 所有格子已按 2026-12-26 的静态复核更新；复核范围与未能确定项见 §10。

## 1. 结论摘要

矩阵共 192 行：已实现 54、部分实现 54、缺失 51、逻辑不同 11、Kcloude 独有 8、不纳入 14（2026-12-28 P6 验收后更新）。主要结论：

1. **P1–P4 的完成声明基本属实**。静态复核 34 项：22 项确认、11 项部分属实、1 项不属实（过期 Token 清理任务不存在）。没有发现「接口返回成功但什么都没做」的接口，但有几处潜伏的只写数据库分支和名不副实的动作（§10）。
2. **新增范围全部缺失**：集群创建（L）、托管集群与集群驱动（M）、集群工具（O）、Rancher Backups、CIS Benchmark、PSA 模板、Support Bundle、Feature Flag 机制、KDM。
3. **与 Rancher 逻辑不同、需要改造的既有实现**：
   - API Token 的 `scope` 是角色名列表，不是「继承用户权限 + 可选集群范围」
   - 「新用户默认全局角色」只有字段，没有代码在创建用户时应用
   - 内置角色不全（Rancher 45 个 RoleTemplate + 14 个 GlobalRole，Kcloude 分别缺 16 个和 9 个）
   - HPA 本地评估循环、告警本地评估引擎、自有 GitOps、通知渠道（处置表，改为 Rancher 模型）
   - 监控/日志组件卸载会删除整个系统命名空间并剥离非本平台安装的 CRD finalizer
   - 审计：授权拒绝、kubectl 直连/exec/集群 shell 完全不审计；业务服务审计只进 MySQL；无脱敏
4. **设置与 Feature Flag**：20 个 Kcloude 设置键中 6 个存了没人用，3 处默认值前后端不一致；没有通用 Feature Flag 机制。
5. **事实更正**：Rancher v2.11.0 没有 Velero 功能；审计由启动参数控制而不是设置键；上游 logging-operator 的 ClusterFlow/ClusterOutput 是命名空间级资源（Kcloude 代码正确，原子计划文字有误）。

## 2. 范围与约束

已确认决策见 `计划.md` §1；独有功能处置规则见 §6；不纳入项见 §7。要点：RKE1 不纳入；云节点驱动只做代码 + 单测并标注未验收；同类独有功能重叠部分改为 Rancher 逻辑，旧数据不迁移。

## 3. 基线与环境（S0 结果）

| 项 | 结果 |
| --- | --- |
| 基线提交 | `6e1ed3f`（分支 `rancher-v2.11-alignment`，250 个文件，+55607 / −2290） |
| 编译 | `bash scripts/build-all.sh` 16 个模块全部通过 |
| 测试 | `bash scripts/test-all.sh` 24 个包 ok、0 失败（10 个包无测试文件） |
| 前端 | `npm run build` 通过（仅 chunk 体积提示） |
| Rancher 工作区 | 已切到 `v2.11.0`，干净 |
| OrbStack | `v1.36.5+orb1` 单节点；残留 P5 联调现场：`cattle-monitoring-system` 的 rancher-monitoring `106.0.0+up66.7.1-rancher.2`（与代码常量一致）、`cattle-dashboards`、`p5-obs-test`（Kafka + alert-exporter）；Logging 未安装 |
| 本机进程 | 上一轮手工启动的 gateway/cluster/auth/observability/system 仍在运行，MySQL/Redis/ES/Kafka 在 Docker |

环境注意事项：

- 仓库的 `.gitignore` 从未被跟踪：`~/.gitignore_global` 忽略了 `.gitignore` 本身。忽略规则只在本地生效，其他克隆不会有。
- 直连 GitHub 不稳定，charts 与 dashboard 用稀疏克隆才成功。
- macOS 没有 `timeout` 命令，`grep` 被封装为其他实现，脚本中用 `/usr/bin/grep`。

## 4. 清单来源与完整性核对

| 来源（v2.11.0） | 数量 | 对应矩阵 |
| --- | --- | --- |
| `pkg/controllers/management` | 34 个包 | A、B、D、I、J、L、M |
| `pkg/controllers/dashboard` | 12 个包 | D、G、L、M |
| `pkg/controllers/provisioningv2` | 9 个包 | G、L |
| `pkg/controllers/capr` | 12 个包 | L |
| `pkg/controllers/managementuser` | 13 个包 | B、C、D、E、I、L |
| `pkg/controllers/managementagent` | 11 个包 | C、E、F |
| 其他控制器（dashboardapi、managementapi、nodedriver、status；managementlegacy、managementuserlegacy 属遗留） | 6 | J、M、L；遗留不纳入 |
| `pkg/api/steve` | 14 个包 | A、D、G、J、P |
| `pkg/api/norman/store` 与 `customization` | 26 + 30 个包 | C、D、E、F、J、L、M |
| `pkg/data/management/role_data.go` 等 | 45 RoleTemplate + 14 GlobalRole | B（§6） |
| `pkg/settings`、`pkg/auth/settings` | 156 个设置键 | J（附录 A） |
| `pkg/features` | 26 个 Feature Flag | J（附录 B） |
| `pkg/auth/providers` | 15 个 Provider | A |
| rancher-webhook v0.7.0 | 27 个校验/变更规则 | P |
| chart 组件（release-v2.11 首批 106.0.0） | fleet、rancher-webhook、rancher-provisioning-capi、system-upgrade-controller、rancher-monitoring、rancher-logging、rancher-istio、longhorn、neuvector、rancher-backup、rancher-cis-benchmark、rancher-gatekeeper(+crd) | G、H、L、O、I |

控制器包与矩阵的逐包对应见 §5.13。

## 5. 差距矩阵

### 5.1 A 认证、用户与 Token

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状（代码依据） | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| A01 | 本地用户创建/更新/启停/重置密码/删除，管理员保护 | `authn_types.go`、`pkg/auth/providers/local`、`controllers/management/auth/user`、webhook `users` | 动作 `services/auth/cmd/server/main.go:209-226`；bcrypt `:67,93,226`；内置管理员保护 `:211,299` | partial | 用户字段与状态语义对齐；删除级联见 A12 | OrbStack | P7 |
| A02 | UserAttribute（Provider 额外属性与组关系） | `authn_types.go`、`user_attribute_handler.go`、webhook `userattribute` | principals/groups/group-members 表已建；无独立 UserAttribute 模型 | partial | 补属性模型 | 单测 | P7 |
| A03 | 用户偏好 | `user_types.go`、`api/steve/userpreferences` | 只有个人资料表单 | partial | 表格偏好、每页数量、语言 | 单测 | P7 |
| A04 | 全部 15 个 Auth Provider | `pkg/auth/providers`、`authn_types.go` | `auth_providers.go`、`saml_providers.go`、`provider_slo.go`；密钥 AES-GCM（`packages/common/k8s/crypto.go:17,33`） | implemented | 生产真实 IdP 验收未做 | 协议级单测 | — |
| A05 | Provider 启停、测试连接、注销 | `pkg/auth/providers`、`auth_config.go` | 已实现 | implemented | — | 单测 | — |
| A06 | Principal/Group 搜索、刷新、组成员 | `pkg/auth/principals`、`providerrefresh` | 已实现手工与周期刷新 | partial | refresh token 持久化；真实 IdP 组变更验收 | 单测 | P7 |
| A07 | 会话 Token、登出失效 | `authn_types.go` Token、`pkg/auth/tokens` | JWT + `tokenVersion`，逐请求比较 `services/auth/internal/rpc/handler.go:218` | partial | Token 元数据（描述、clusterId、enabled）未对齐 | 单测 | P7 |
| A08 | API Token：继承用户权限、可选 clusterId、TTL、描述、启用、哈希 | `authn_types.go` Token、`pkg/auth/tokens`、`token-hashing` | sha256 `services/system/cmd/server/tokens.go:39`；过期检查 `:253`；`scope` 为角色名列表 `:122-124,259-263` | different | scope 改为继承用户权限 + 可选集群范围 | OrbStack | P7 |
| A09 | 过期/吊销 Token 清理 | `pkg/auth/tokens/purge_daemon.go` | 全仓库无清理任务 | missing | 新增清理循环 | 单测 | P7 |
| A10 | Kcloude MFA | 无 | 已实现 TOTP 与强制绑定 | custom-only | 保留 | — | — |
| A11 | 改密、设密、首登强制改密、bootstrap 管理员密码 | `ChangePasswordInput`、`SetPasswordInput`、`bootstrap_password.go`、`resetpassword.go`、`first-login` 设置 | 有改密与重置；首登改密、bootstrap 密码无 | partial | 补首登改密；bootstrap 按环境变量保留 | OrbStack | P7 |
| A12 | 用户删除级联清理（Token/绑定/偏好/密钥） | `user_cleanup.go`、`bindings_cleanup.go`、`key_cleanup.go` | 清理全局/集群/项目/组成员数据（现有计划 §4.0） | partial | 核对 Token 与偏好清理 | 单测 | P7 |
| A13 | 用户组信息周期重同步 | `auth-user-info-max-age-seconds`、`auth-user-info-resync-cron` | 有周期刷新，无对应设置键 | partial | 暴露设置 | 单测 | P7 |
| A14 | 最近登录展示 | `user-last-login-default` | 缺失 | missing | 记录并展示 | 单测 | P7 |

### 5.2 B RBAC 与权限

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状（代码依据） | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| B01 | RoleTemplate：context、rules、继承、builtin、locked、administrative、hidden、聚合标签、创建者默认 | `authz_types.go`、`rolebuilder.go`、webhook `roletemplate` | `services/auth/internal/rbac/types.go:31-40` 有 context/rules/inherited/builtin/locked | partial | 补 administrative、hidden、labels、creatorDefault | 单测 | P7 |
| B02 | 内置角色全集 | `role_data.go`、`pkg/rbac/common.go`、`pkg/data/dashboard/fleet.go` | 核心角色已内置，缺口清单见 §6 | partial | 按阶段补齐（P7/P8/P9/P10） | 单测 | P7+ |
| B03 | GlobalRole/Binding、新用户默认角色、restricted-admin | `authz_types.go`、`globalroles`、webhook `globalrole`/`globalrolebinding` | `types.go:42-66`；`newUserDefault` 仅字段与前端列（`rbac.jsx:68`），无应用代码 | partial | 创建用户时应用默认角色；补 restricted-admin 等 | OrbStack | P7 |
| B04 | CRTB 与集群成员 | `crtb_handler.go`、`managementuser/rbac` | `types.go:78-84`；下游 ClusterRoleBinding `downstream_rbac.go:204-229`；Pending `:96,126` | implemented | — | OrbStack | — |
| B05 | PRTB 与项目成员（含 ServiceAccount 主体） | `prtb_handler.go`、`prtb_sa_controller` | `types.go:86-93`，主体仅用户/组 | partial | 补 ServiceAccount 主体 | 单测 | P7 |
| B06 | 下游 RBAC 同步与 impersonation | `managementuser/rbac`、`impersonation_handler` | impersonation `packages/common/k8s/kubeconfig.go:297-302`；reconcile `downstream_reconcile.go`；管理员不走 impersonation，用平台凭据操作（`kubeconfig.go:320-321`） | partial | 管理员也按身份 impersonation；自定义 RoleTemplate 的下游规则矩阵 | OrbStack | P7 |
| B07 | 聚合角色模板 | `aggregated-role-templates`、`roletemplates/common.go` | 未见对应实现 | partial | 下游聚合 ClusterRole | OrbStack | P7 |
| B08 | Fleet Workspace 权限 | `FleetWorkspacePermission`、`fleetworkspace` | 已实现 `fleetworkspace-*` 角色与 RoleBinding 同步（P4） | implemented | — | OrbStack | — |
| B09 | 创建者成为 owner（Project/Cluster/ClusterTemplate） | webhook `project`、`clustertemplate_rbac.go` | P8 已实现：供给集群创建者自动绑定 `cluster-owner`，模板成员绑定与 Project 绑定调用安全服务；本地用 `p8alice`/`p8bob` 验证创建者可见/可暂停删除、他人 403，模板成员路径待复验 | implemented | 模板成员/Project 绑定运行时复验 | 本地运行时 | P8 |
| B10 | 全局命名空间访问 | `norman/customization/globalnamespaceaccess` | 缺失 | missing | 全局角色授予所有命名空间访问的实现 | 单测 | P7 |
| B11 | 系统账号与服务账号 impersonation | `systemaccount`、`managementuser/nsserviceaccount` | 内部任务使用系统身份 | partial | 核对范围限制与审计 | 单测 | P7 |
| B12 | RBAC 资源保护校验 | webhook `rbac.authorization.k8s.io/{clusterrole,clusterrolebinding,role,rolebinding}` | 缺失 | missing | 禁止修改平台托管的角色与绑定 | OrbStack | P7 |
| B13 | 默认管理员与保护 | `ensure_admin_user.go`、`no-default-admin` | 有内置 admin 保护 | partial | `no-default-admin` 语义 | 单测 | P7 |
| B14 | 遗留绑定清理 | `legacy_grb_cleaner`、`legacy_rt_cleaner`、`legacy_prtb_cleaner` | 不适用 | not-applicable | — | — | — |
| B15 | 校验规则：globalrole、globalrolebinding、roletemplate、crtb、prtb、project | rancher-webhook v0.7.0 对应包 | 业务层有部分校验 | partial | 按 webhook 规则补齐 | 单测 | P7 |
| B16 | 未识别资源的默认授权 | Rancher 默认拒绝 | `knownAPIModules` 白名单 + `TestUnknownModuleDefaultsToDeny`（`services/auth/internal/rbac/permission.go`），未登记模块默认拒绝 | implemented | — | 单测 | P5 |

### 5.3 C 租户、Project、Namespace 与配额

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状（代码依据） | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| C01 | Project 模型（Kcloude 租户映射为 Project） | `authz_types.go` | 已实现 | implemented | — | OrbStack | — |
| C02 | Project 生命周期、Default/System、creator owner | `management/auth/project_cluster` | 已实现，含 conditions（`project_conditions.go`） | implemented | — | OrbStack | — |
| C03 | Namespace CRUD 与归属 | `norman/customization/namespace`、`managementagent/nslabels` | 已实现 | implemented | — | OrbStack | — |
| C04 | Namespace 移动/解除归属及校验 | `norman/customization/project`、webhook `namespace/projectannotations` | 已实现 | implemented | — | OrbStack | — |
| C05 | Project 成员 | PRTB | 已实现 | implemented | — | OrbStack | — |
| C06 | Project ResourceQuota（limit/usedLimit） | `resource_quota_types.go`、`managementuser/resourcequota` | 总量校验 `project_resources.go:1068-1114` | implemented | — | OrbStack | — |
| C07 | Namespace 默认配额、容器默认 LimitRange | `ProjectSpec`、`ContainerResourceLimit` | 已实现 | implemented | — | OrbStack | — |
| C08 | Project 网络隔离 | `network_policy_types.go`、`managementuser/networkpolicy` | 已实现 `np-default`（只放行同项目与 System 项目）与集群级 `enableNetworkPolicy` 开关：false 时删除 Rancher 管理的默认策略并保留用户自定义策略，true 时重建；供给集群创建/更新同步字段；单测与 Docker Desktop 运行时验收通过；P8 前端表单已提供开关 | implemented | 浏览器点击验收待补 | 单测 + 本地运行时 | P9/P10 |
| C09 | Namespace 删除保护 | webhook `core/v1/namespace/deleteNamespace` | 已补齐：`local`/`fleet-local` 删除在通用资源接口被拒绝（管理员同样拒绝）；其他系统命名空间按 `IsProtectedNamespace` 限制非管理员写入；命名空间删除保护核对记录见 `docs/P7_WEBHOOK_RULES.md` #5 | confirmed | 保持 | 单测 `TestGenericProtectedNamespacesCannotBeDeleted` | P7 |
| C10 | Namespace 资源请求限制校验 | webhook `core/v1/namespace/requestlimits` | 托管配额写入保护已有 | partial | request ≤ limit、项目配额内校验 | 单测 | P7 |
| C11 | PSA 标签修改权限 | webhook `core/v1/namespace/psalabels` | P6 已实现：网关 `namespaces updatepsa` 特例 + `POST /api/security/project-namespaces/:id/psa`，仅 admin/cluster-owner/cluster-admin，写 Namespace 标签并审计；非 owner 403 实测通过 | implemented | — | OrbStack | P6 |
| C12 | Project 删除（级联 Namespace 选项） | `norman/customization/project`、webhook `project` | 内置 Project 禁删 | partial | 级联删除选项 | OrbStack | P7 |

### 5.4 D 导入集群与集群管理

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状（代码依据） | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| D01 | 导入：注册 Token + Agent 注册 | `cluster_types.go`、`management/imported` | `registration.go:93,135` | implemented | — | OrbStack | — |
| D02 | 注册命令/manifest/过期/重置 | `dashboard/clusterregistrationtoken` | TTL 1 分钟–7 天 `registration.go:29-31`；sha256 `:63` | implemented | — | OrbStack | — |
| D03 | Agent 部署/连接/心跳/重连 | `management/clusterdeploy`、`clusterconnected`、`clusterstatus` | 已实现（P2） | implemented | — | OrbStack | — |
| D04 | 集群列表/详情/条件 | `ClusterStatus`、`clusterstats` | 条件与心跳已实现 | partial | 资源请求量/限制量统计（D17） | OrbStack | P7 |
| D05 | 用户 kubeconfig 与集群代理 | `provisioningv2/kubeconfig`、`api/steve/proxy`、`clusterrouter` | `kubeconfig_tokens.go:24-25,61`；`kubeconfig_proxy.go:44,155,231-234` | implemented | — | OrbStack | — |
| D06 | 集群成员 CRTB | `crtb_handler` | 已实现 | implemented | — | OrbStack | — |
| D07 | 断开/删除/级联清理 | `management/clustergc` | `cleanup_p2.go:23-58`（重试 3 次、删 Agent CRB） | implemented | — | OrbStack | — |
| D08 | 节点同步/容量/污点/标签 | `managementuser/nodesyncer` | 已实现 | implemented | — | OrbStack | — |
| D09 | cordon/uncordon/drain | `management/node` | `k8s.go:150-173`（PDB 429 退避、blockedReasons） | implemented | — | OrbStack | — |
| D10 | 节点元数据编辑 | `machine_types.go` MetadataUpdate | 已实现 | implemented | — | OrbStack | — |
| D11 | K3s/RKE2 版本升级 | `management/k3sbasedupgrade`、`importedclusterversionmanagement` | `upgrade_actions.go:25-30,142,162,228` | implemented | — | OrbStack | — |
| D12 | kubectl Shell | `api/steve/clusters/shell` | 已实现（60 秒 ticket） | implemented | 审计缺失见 J05 | OrbStack | — |
| D13 | （原不纳入）集群创建、云凭据、驱动 → 纳入 | — | P8 已实现供给集群、云凭据、节点驱动与模拟节点注册/Plan；P9 已实现托管集群（AKS/EKS/GKE）与 Kontainer 驱动、云凭据匹配、刷新续期、导入/删除与模拟云 API 验收；真实云 API/云驱动机器/真实节点未验收 | partial | 见 L、M；真实云与真实节点待验收 | 本地运行时（模拟节点/模拟云） | P8/P9 |
| D14 | （原不纳入）ETCD 备份、证书轮换、加密密钥轮换 → 纳入 | — | P8 已实现快照/恢复/轮换意图、条件与节点回报回填（本地模拟验收）；周期/S3/真实执行/KMS 未实现/未验收 | partial | 见 L11–L13、I09 | 单测+未验收 | P8 |
| D15 | 系统组件状态（Agent、fleet、webhook、SUC） | `ClusterComponentStatus`、`clusteroperator` | 仅 Agent 条件 | partial | 组件状态表 | OrbStack | P7 |
| D16 | 集群级事件 | Events | P5 事件中心（代码完成） | partial | P5 验收 | OrbStack | P5 |
| D17 | CPU/内存/Pod 的请求量与限制量统计 | `management/clusterstats` | 只有容量与心跳 | partial | 列表与详情统计 | OrbStack | P7 |
| D18 | Agent 升级到目标版本 | `management/agentupgrade` | 已实现隧道滚动升级 | implemented | — | OrbStack | — |
| D19 | Agent 部署定制（tolerations/affinity/resources/PDB/优先级） | `AgentDeploymentCustomization`、`cluster-agent-default-*` | 缺失 | missing | manifest 与设置 | 单测 | P7 |
| D20 | Agent TLS 模式 | `agent-tls-mode`、`cacerts` | manifest 生成有 `wss://` 要求，TLS 模式未对齐 | partial | strict/system-store | 单测 | P7 |
| D21 | 自动安装 system-upgrade-controller | `managed-system-upgrade-controller` | 未安装时只拒绝（`upgrade_actions.go:228`） | different | 开关开启时自动安装 chart | OrbStack | P7 |
| D22 | 集群 YAML 导出/导入 | `ExportOutput`、`ImportClusterYamlInput` | 缺失 | missing | 导入导出 | OrbStack | P7 |
| D23 | 集群认证 Token 与用户属性下发 | `managementuser/clusterauthtoken`、`cavalidator` | 网关逐请求校验（等价路径） | different | 保持 Kcloude 路径，核对等价性 | OrbStack | P7 |
| D24 | 下游系统资源写保护 | `api/steve/disallow` | 已实现系统 Namespace 与托管策略保护 | implemented | — | OrbStack | — |
| D25 | 隐藏本地集群 | `hide-local-cluster` | Kcloude 无本地集群概念 | not-applicable | — | — | — |
| D26 | 删除集群时清理全部模块的数据 | `management/clustergc` | `cleanupServiceURLs()` 已包含 fleet 与 system；fleet 新增 `ClusterCleanup` 钩子与 `fleet_cleanup_tasks` reconcile；OrbStack 验收通过（正常删除清理、不可达落库补删、未安装成功） | implemented | — | OrbStack | P4b |

### 5.5 E 工作负载

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状 | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| E01 | Deployment 全生命周期（含暂停、回滚到指定版本、多容器） | `project.cattle.io/v3`、`managementagent/workload` | 动作 scale/restart/rollback/image/logs；P4b 已补 pause/resume、按 revision 回滚与内部接口；多容器表单仍待 P7 | partial | 多容器表单与剩余边界（P7） | OrbStack | P7 |
| E02 | Pod 日志/事件/终端 | `api/steve/clusters` | 日志/事件/终端 ticket 已实现（`k8s.go:578-705`、`terminal.go:62-79`）；`terminal` 动作名不副实，只是一次性只读命令 | implemented | 整改 `terminal` 命名 | OrbStack | P7 |
| E03 | StatefulSet | 同 E01 | 已实现 | implemented | — | OrbStack | — |
| E04 | DaemonSet | 同 E01 | 已实现 | implemented | — | OrbStack | — |
| E05 | Job | 同 E01 | 已实现 | implemented | — | OrbStack | — |
| E06 | CronJob | 同 E01 | 已实现 | implemented | — | OrbStack | — |
| E07 | ReplicaSet | 同 E01 | 已实现 | implemented | — | OrbStack | — |
| E08 | 完整 PodTemplate 表单 | `norman/customization/workload` | 已实现 | implemented | — | OrbStack | — |
| E09 | YAML Apply/Dry-run/Diff | `norman/customization/yaml` | 通用资源接口有 dry-run 与 diff（`services/cluster/cmd/server/generic_resources.go:572-741`）；工作负载页的「YAML 导入」是立即生效的 apply（`services/workload/cmd/server/k8s.go:1457-1617`）；diff 是朴素 JSON 比较，未经服务端合并 | partial | 工作负载入口补 dry-run/diff；diff 按服务端语义 | OrbStack | P7 |
| E10 | Watch/Informer/事件推送 | `managementuser/healthsyncer`、`managementagent/workload` | Agent 监听 22 种资源（`services/agent/cmd/agent/informers.go:25-48`）；resync 为 0，500ms 合并窗口；未监听 events、namespaces、serviceaccounts | partial | 按需扩展监听；断线重连验收 | OrbStack | P7 |
| E11 | Helm release 查看 | `catalog.cattle.io/v1` | 已实现（P4） | implemented | — | OrbStack | — |
| E12 | Windows 工作负载支持 | `managementuser/windows`、`windows_types.go` | 可通过通用字段表达，无专属处理 | partial | 调度与污点处理 | 单测 | P7 |
| E13 | 工作负载健康汇总 | `managementuser/healthsyncer` | 仅就绪副本数 | partial | 健康条件 | OrbStack | P7 |
| E14 | Pod 资源使用与公共端点 | `managementagent/podresources`、`targetworkloadservice` | Pod 级 CPU / 内存按 namespace,pod 聚合可查（`monitoring_query.go` `workloadCPU` / `workloadMemory`）；`kubectl top` 与原生 HPA 依赖的 `metrics.k8s.io` 来自集群自身 metrics-server（Rancher Monitoring 同样不提供，prometheus-adapter 只提供 `custom.metrics.k8s.io`）；Pod 端口代理（targetworkloadservice）缺失 | partial | Pod 端口代理入口 | OrbStack | P7 |

### 5.6 F 网络、存储、配置与策略

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状 | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| F01 | Service 完整 spec | `managementagent/{endpoints,externalservice}` | 已实现；不支持 ExternalName，selector 只支持 k=v，Service 自身的 labels 被设成 pod selector（`services/network/cmd/server/k8s.go:183`） | implemented | 修正 labels 行为 | OrbStack | P7 |
| F02 | Ingress 完整规则/TLS | `managementagent/{ingress,ingresshostgen}` | 已实现 | implemented | 主机名生成见 F16 | OrbStack | — |
| F03 | NetworkPolicy | `managementuser/networkpolicy` | 已实现 | implemented | — | OrbStack | — |
| F04 | Endpoints/DNS 关联视图 | `managementagent/{endpoints,dnsrecord}` | 有 kubeEndpoint 类型，无独立视图 | missing | 端点与 DNS 记录页面 | OrbStack | P7 |
| F05 | Ingress Controller 状态 | dashboard 集成 | 已实现 | implemented | — | OrbStack | — |
| F06 | Istio / Service Mesh | rancher-istio chart、`istio-virtual-service-ui` | implemented | 已实现 Istio 集群工具安装与 VirtualService/DestinationRule 页面/CRUD、Feature 开关；OrbStack 与 Docker Desktop 已安装并验证资源 CRUD/kubectl/412；Kiali/真实网关流量未验收 | 单测 + 本地运行时 | P10 |
| F07 | PVC 完整 spec 与扩容 | `norman/customization/persistentvolumeclaim` | 扩容已实现；创建不支持 volumeMode、dataSource（PVC 克隆）、selector（`services/storage/cmd/server/k8s.go:80-148`） | partial | 创建 PVC 时可选 dataSource/volumeMode | OrbStack | P7 |
| F08 | PV | K8s 资源 | 已实现 | implemented | — | OrbStack | — |
| F09 | StorageClass 与默认类 | `norman/store/storageclass` | 已实现，含默认类切换（`services/storage/cmd/server/k8s.go:359-378,493-520`）；缺 mountOptions、allowedTopologies；切换默认类非原子 | implemented | 补字段；原子化 | OrbStack | P7 |
| F10 | VolumeSnapshot | K8s snapshot CRD | 已实现 | implemented | — | OrbStack | — |
| F11 | ConfigMap | `norman/store/secret` 同类 | 已实现 | implemented | — | OrbStack | — |
| F12 | Secret 值查看与 immutable | `norman/customization/secret`、`norman/store/secret` | values 动作与 immutable 保护已实现；读明文与「config 模块写权限」绑定，靠角色名约定判断（`services/gateway/cmd/server/authorize.go:113-150`） | implemented | 随 RBAC 对齐改为按资源权限 | OrbStack | P7 |
| F13 | HPA | `norman/store/hpa` | P4b 已下线本地评估循环与 `evaluate`；原生 HPA 支持完整 `autoscaling/v2` 指标与 `behavior`；OrbStack 验收通过（CPU 与自定义指标 HPA `ScalingActive=True`） | implemented | — | OrbStack | P4b |
| F14 | PDB/LimitRange/ResourceQuota/CRD 动态资源 | Steve 通用资源 | 已实现 | implemented | — | OrbStack | — |
| F15 | ServiceAccount、Certificate、Registry、BasicAuth/SSH | `project.cattle.io/v3` | 已实现 | implemented | — | OrbStack | — |
| F16 | Ingress 主机名自动生成 | `managementagent/ingresshostgen` | 无 | different | 空 host 时的生成规则 | 单测 | P7 |
| F17 | 集群证书视图与到期 | `norman/store/cert`、`managementuser/certsexpiration` | P6 已实现：`GET /api/cluster/clusters/:id/certificates` 与 `GET /api/cluster/certificates` 解析 TLS Secret；6 小时巡检写 `CertificatesExpiring` 条件；OrbStack 10 天自签证书实测 | implemented | — | OrbStack | P6 |
| F18 | CRD 对象本身的增删改查 | `norman/store/crd` | 通用资源页可浏览，不能管理 CRD | partial | CRD 管理入口 | OrbStack | P7 |
| F19 | API Service 状态视图 | `norman/store/apiservice`、`dashboard/apiservice` | 缺失 | missing | 状态列表 | OrbStack | P7 |
| F20 | OCI 仓库目录 | `norman/customization/oci` | 缺失 | missing | P7 设计前确认用途 | 单测 | P7 |

### 5.7 G 应用、Helm 与 GitOps

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状 | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| G01 | 全局 ClusterRepo 与集群级 Repo | `catalog.cattle.io/v1`、`pkg/catalogv2` | 全局仓库支持 HTTP/OCI/Git；P4b 补 `enabled`/`refreshInterval`/退避/启停动作/定时刷新/默认仓库 seed；按 Q14 不新增集群级 Repo；OrbStack 验收通过（启停/退避恢复/默认仓库 seed） | implemented | — | OrbStack | P4b |
| G02 | Helm App 生命周期与操作选项 | `pkg/catalogv2/helmop`、`dashboard/helm`、`api/steve/catalog`、`api/steve/catalog/types/rest.go:28-95` | P4b 已补 timeout/wait/noHooks/disableOpenAPIValidation、force/takeOwnership/historyMax/cleanupOnFail/resetValues、upgrade 自动 install、多 chart、generateName、labels/annotations、卸载 dryRun/keepHistory/noHooks、回滚按 upgrade 旧版本、Project 命名空间绑定与视图；OrbStack 验收通过 | implemented | — | OrbStack | P4b |
| G03 | Fleet：Workspace/GitRepo/Bundle/BundleDeployment/Cluster/ClusterGroup | `pkg/fleet`、`provisioningv2/{fleetcluster,fleetworkspace}` | P4b 补 GitRepo 字段白名单/校验、logs/resources、BundleDeployment force-sync/resources、correct-drift 父 GitRepo 影响范围、跨 workspace 去重、Agent-only TokenRequest 续期；OrbStack 双集群验收通过 | implemented | — | OrbStack×2 | P4b |
| G04 | Kcloude 自有 GitOps | 无 | P4b 已下线 `delivery` GitOps 资源/动作/循环/前端/菜单/RBAC 别名与 `delivery_gitops_apps` 表；OrbStack 验收通过（旧入口 404） | implemented | — | OrbStack | P4b |
| G05 | Kcloude 发布管理 | 无 | P4b 发布单回滚/暂停/镜像更新改走 workload 内部接口，记录 `deploymentRevision`，台账保留；OrbStack 验收通过 | implemented | — | OrbStack | P4b |
| G06 | UI 插件机制 | `catalog.cattle.io/v1` UIPlugin | 不适用 | not-applicable | — | — | — |
| G07 | 默认仓库（rancher-charts、partner、rke2） | `chart-default-url`、`chart-default-branch`、`partner-chart-default-*` | P4b 启动时幂等 seed `rancher-charts`/`rancher-partner-charts`，读取 system 设置；rke2 留待 P8；OrbStack 验收通过 | implemented | — | OrbStack | P4b |
| G08 | App 列表覆盖全部命名空间 release | `dashboard/helm/apps` | 已实现全部命名空间 release 同步；P4b 补 `helm-apps?projectId=` Project 视图与 auth Project 内部接口；OrbStack 验收通过 | implemented | — | OrbStack | P4b |
| G09 | Fleet chart 安装与集群→Workspace 分配 | `dashboard/fleetcharts`、`fleetworkspace`、`fleet-default-workspace-name` | P4b 集群记录新增 `fleetWorkspaceName`，Agent 连接自动注册、Fleet 安装后补注册、workspace 迁移与 Feature 开关；OrbStack 双集群验收通过 | implemented | — | OrbStack×2 | P4b |
| G10 | 系统 chart 部署方式（webhook/capi/fleet） | `provisioningv2/managedchart`、`dashboard/systemcharts` | Kcloude 自有安装方式 | not-applicable | — | — | — |

### 5.8 H 可观测性

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状 | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| H01 | Monitoring 部署与组件状态 | rancher-monitoring chart | `stack.go`、`helm.go`：Rancher v2.11 对齐版本，install / configure / uninstall 以 admin 与 cluster-owner 实测通过；安装状态用平台身份读 Helm release | implemented | — | OrbStack | — |
| H02 | 指标查询 | Prometheus | `monitoring_query.go`：query / range / 总览实测；Project 受限用户只见 Project 范围数据，集群级指标 `null` + 原因；自定义 PromQL 保持 impersonation | implemented | — | OrbStack | — |
| H03 | 监控 Dashboard | cattle-dashboards | Kcloude 自有 Dashboard，后端总览 API 实测通过，前端页面沿用 | implemented | — | OrbStack | — |
| H04 | 告警规则 | PrometheusRule | 本地评估引擎已下线；PrometheusRule / ServiceMonitor / PodMonitor 为真实资源 CRUD（项目成员在自身命名空间、cluster-owner 在组件命名空间均实测） | implemented | — | OrbStack | — |
| H05 | Receiver/Route/Silence/恢复 | AlertmanagerConfig、rancher-alerting-drivers | 全链路实测：告警 → 命名空间级 AlertmanagerConfig 路由 → 集群内 webhook 接收器 → 事件 → 静默（Alertmanager `suppressed`）→ 解除 → resolved。与 Rancher 一致的限制：告警默认不带 `namespace` 标签，规则需显式声明才能命中同命名空间路由（rancher/rancher#41585） | implemented | 限制写入文档 | OrbStack | — |
| H06 | 告警事件查询/确认/静默 | Monitoring UI | 事件从集群 Alertmanager 同步（30s 轮询 + 手动 sync），ack / related-logs / silence 动作；resolve 每个事件只记一次 | implemented | — | OrbStack | — |
| H07 | 通知渠道 | rancher-alerting-drivers | 告警通知经 Alertmanager 接收器；平台通知 `services/system/notify.go`：Webhook / 短信 / 邮件真实投递实测，未配置渠道 501，审计脱敏；企业微信 / Slack / PagerDuty 未端到端验证 | implemented | 企微 / Slack / PagerDuty 端到端 | OrbStack | — |
| H08 | Logging：Flow/ClusterFlow/Output/ClusterOutput | rancher-logging chart | `logging_resources.go`：Flow / Output（项目成员）与 ClusterFlow / ClusterOutput（cluster-owner，控制命名空间）增删改查实测通过；Flow 校验接受 operator 4 的 localOutputRefs / globalOutputRefs | implemented | — | OrbStack | — |
| H09 | 日志采集与检索 | rancher-logging | Pod → Fluent Bit → fluentd → Kafka → ES / MySQL，约 40 秒可检索；ES 停机回退 MySQL；ES `kubernetes*` 字段改 flattened 映射 | implemented | — | OrbStack | — |
| H10 | 事件中心 | K8s Events | `events_center.go`：admin 全量、项目成员只见自身命名空间、越权 403 实测通过 | implemented | — | OrbStack | — |
| H11 | 组件卸载安全 | Helm 语义 | 只卸载主 chart release，保留系统命名空间、CRD chart 与用户自定义资源，清理 Kcloude 自建对象；`remove-crds` 只删该 chart 的 CRD（实测：卸载 logging 后 14 个 logging CRD 仅在 remove-crds 后删除，10 个 monitoring CRD 保留） | implemented | — | OrbStack | — |
| H12 | Grafana 与内置仪表盘 | cattle-dashboards | Grafana 由 chart 安装并带内置仪表盘；入口经网关 `/v1/grafana/<cluster>/` 返回 200；项目成员取票据 403（与 Rancher 一致） | implemented | — | OrbStack | — |
| H13 | CIS 扫描失败告警 | rancher-cis-benchmark alertingrule | P6 已实现：安装 chart 默认开启 `alerts.enabled`，周期扫描 `scanAlertRule` 生成 `PrometheusRule`（`CISScanHasFailures`/`CISScanHasCompleted`），`Alerted=True`；未安装 Monitoring 返回 412 | implemented | — | OrbStack | P6 |
| H14 | 应用内用户通知 | `notification_types.go` RancherUserNotification | 缺失 | missing | 通知中心 | OrbStack | P7 |

### 5.9 I 备份与安全

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状 | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| I01 | Rancher Backups：Backup（周期/保留/S3/加密）、Restore、ResourceSet | rancher-backup chart、`resources.cattle.io/v1` | P6 已实现：ResourceSet、平台备份（本地/S3、AES-256-GCM、保留份数、任务表）、恢复（prune/维护 503/Stalled）、文件与存储浏览；真实 MinIO 验收通过（备份/保留 2 份/从 MinIO 恢复，探针恢复 `minio-before`），全量 `kcloude-full` 58 表 / 49,089 行 `prune=true` 恢复通过 | implemented | — | OrbStack + MinIO | P6 |
| I02 | CIS Benchmark / ClusterScan（Benchmark、Profile、Report、计划扫描、保留） | rancher-cis-benchmark chart、`cis.cattle.io/v1` | P6 已实现：安装 chart 复用 operator，Profile/ClusterScan/Report/Benchmark 管理，标准 `cis-1.11` 133 项扫描、周期/保留/告警、报告下载；OrbStack 验收通过；真实 k3s（k3d v1.32.5+k3s1）验证 operator 识别 k3s provider、`k3s-cis-1.11` 132 项扫描生成报告并同步（132 项全部 fail，未逐项分析原因）；rke2 未验证 | implemented | — | OrbStack + k3s | P6 |
| I03 | PSA 配置模板 | `pod_security_types.go`、webhook psa、默认模板 privileged/restricted | P6 已实现：模板 CRUD、内置 privileged/restricted、集群默认模板、Namespace 标签动作、自动补齐与 reconcile（跳过系统命名空间、不覆盖手工标签）；restricted 拦截特权 Pod、非 owner 403、被引用删除 409 实测通过 | implemented | — | OrbStack | P6 |
| I04 | Kcloude 自定义安全扫描 | 无 | P6 已并入 ClusterScan 自定义 Benchmark（`kcloude-security`），删除 `scan.go`、`/api/security/scan` 与 `security_checks` 表；自定义扫描与报告下载实测通过 | custom-only | — | OrbStack | P6 |
| I05 | Kcloude 卷快照备份策略 | 无 | P6 已对齐流程层：`retentionCount`、`conditions`/`lastSnapshotTs`/`nextSnapshotAt`/`observedGeneration`、`ops_backup_jobs` 任务落库、`restore` 支持 `batch`/`targetNamespace` 与调用者身份；真实 VolumeSnapshot 验收通过（external-snapshotter + csi-driver-host-path，快照 Ready，跨命名空间预置快照恢复 PVC Bound、Pod 读取 `p6`） | custom-only | — | OrbStack + CSI hostpath | P6 |
| I06 | Kcloude 巡检任务 | 无 | P6 已并入 ClusterScan 自定义 Benchmark（`kcloude-inspection`），删除 `inspect.go`、`/api/ops/inspections` 与 `ops_inspections` 表；6 项巡检扫描实测通过 | custom-only | — | OrbStack | P6 |
| I07 | 证书到期检查与通知 | `management/certsexpiration`、`managementuser/certsexpiration` | P6 已实现到期列表、集群条件 `CertificatesExpiring` 与条件变化通知（经 `SVC_SYSTEM` `/internal/notify` 发送到系统通知渠道，相同条件不重复发送）；Webhook 实测收到 `集群证书即将到期` | implemented | — | OrbStack + Webhook | P6 |
| I08 | RKE1 EtcdBackup | `management/etcdbackup` | 不适用 | not-applicable | — | — | — |
| I09 | 密钥加密轮换与 KMS | `rke.cattle.io/v1` EncryptionKeyRotation | P8 已实现轮换意图/generation/条件与节点回报回填（本地模拟验收）；节点侧执行与 KMS provider 未实现/未验收 | partial | 见 L13 | 单测+未验收 | P8 |

### 5.10 J 系统设置与平台

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状 | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| J01 | Settings 全量（156 键） | `pkg/settings`、`pkg/auth/settings` | 20 个键，无统一注册表与默认值表 | partial | 逐键建立「键→消费方→测试」 | 单测 | P7 |
| J02 | Feature Flags（26 个） | `pkg/features` | 无通用机制；RBAC 中的 `features` 权限名悬空 | missing | Feature 模型与启停 | 单测 | P7 |
| J03 | 设置真正生效 | `pkg/settings` 消费方 | 6 个键存了没人用；`auditRetention`、`mfa`、`license` 默认值不一致 | partial | 无消费方的实现或移除 | 单测 | P7 |
| J04 | 品牌与横幅 | `ui-*` 设置 | 仅 `platformName` | partial | 品牌、横幅、首页 | 单测 | P7 |
| J05 | 审计日志（启动参数：路径、级别 0–3、留存） | `main.go`、`pkg/auth/audit` | 两条写入路径行为不同；授权拒绝、kubectl 直连、exec、shell 不审计；无脱敏 | different | 按 Rancher 语义重做覆盖与脱敏 | OrbStack | P7 |
| J06 | 审计转发 | 无 | Kafka/Webhook/Syslog 转发只覆盖网关路径 | custom-only | 保留并补齐覆盖 | OrbStack | P7 |
| J07 | License | 无 | 已实现，仅到期生效 | custom-only | 保留 | — | — |
| J08 | Support Bundle | `api/steve/supportconfigs/generator.go` | 缺失 | missing | 生成、脱敏、下载 | OrbStack | P7 |
| J09 | 通用发现与 CRD 资源浏览 | Steve | 已实现 | implemented | — | OrbStack | — |
| J10 | UI 插件 / NavLink | `ui.cattle.io` | 不适用 | not-applicable | — | — | — |
| J11 | KDM 地址与本地镜像服务 | `rke-metadata-config`、`pkg/channelserver` | P8 已实现 `rke-metadata-config` 读取、KDM 缓存/离线 stale 兜底与内置版本；本地内置/刷新验收通过；真实远端 KDM 与本地镜像服务未验收 | partial | 见 L02 | 单测+未验收 | P8 |
| J12 | 系统默认镜像仓库 | `system-default-registry` | 各处独立覆盖 | partial | 统一设置 | 单测 | P7 |
| J13 | 遥测、CSP adapter | `telemetry-opt`、`managedcharts/cspadapter` | 不适用 | not-applicable | — | — | — |
| J14 | Rancher 专有设置（RKE1 engine-*、`ignore-node-name`、`cli-url-*`、`api-ui-version`、`server-image` 等） | `pkg/settings` | 不适用 | not-applicable | — | — | — |

### 5.11 L 集群创建（RKE2/K3s）

P8 已实现 `kcloude-provisioning`（RKE2/K3s 供给）并通过本地 API 运行时验收（模拟节点注册/Plan/上报）；真实节点引导、云驱动真实 API、S3/KMS、升级并发编排、节点侧快照/轮换执行与前端页面等未完成/未验收项见 `docs/PENDING_ACCEPTANCE.md`。

| ID | Rancher 能力 | v2.11.0 依据 | 状态 | 处置与验收结果 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- |
| L01 | Cloud Credential | `CloudCredential`、`management/cloudcredential` | implemented | P8 已实现凭据 CRUD、按 provider 字段校验、AES-256-GCM 加密、响应脱敏、创建者/admin 可见、被引用删除 409；单测与本地网关运行时验收通过 | 单测 + 本地运行时 | P8 |
| L02 | 驱动元数据与版本（KDM） | `pkg/kontainerdrivermetadata`、`rke-metadata-config` | partial | 已实现内置 K3s/RKE2 版本、驱动 schema、缓存与远端抓取失败离线 stale 兜底；单测与本地内置/刷新验收通过；真实远端 KDM 与本地镜像服务未验收 | 单测 + 本地运行时 | P8 |
| L03 | 节点驱动管理 | `NodeDriver`、`controllers/nodedriver`、webhook `nodedriver` | implemented | 已实现 11 个内置驱动、动态驱动创建/schema 下载/二进制校验和/启停/刷新/删除与内置删除 409；单测与本地运行时验收通过 | 单测 + 本地运行时 | P8 |
| L04 | 机器池与机器配置 | `provisioning/rke.go` RKEMachinePool、`rke-machine-config.cattle.io`、`capr/dynamicschema` | partial | 已实现按 provider 机器配置校验/CRUD、机器池角色/数量/标签/污点/drainBeforeDelete 与 Pending 机器记录；滚动替换并发、先增后减与真实云机器未实现/未验收 | 单测 + 本地运行时（模拟） | P8 |
| L05 | Custom 注册集群 | `provisioningv2/cluster/import`、`RKEBootstrap`、`capr/bootstrap` | partial | 已实现注册命令/manifest、Token 哈希与重置、insecure/Windows 命令、worker 加入地址；本地 API 模拟 server/worker 注册与 2/2 节点 Active 通过；真实节点安装未验收 | API 模拟节点 + 待真实节点 | P8 |
| L06 | 云驱动机器创建 | `capr/machineprovision`、`machinenodelookup` | partial | 驱动管理与机器池记录已实现；云机器初始 Pending 并标注「云驱动已实现、未真实验收」，未调用真实云 API 创建/查找/删除主机 | 单测 + 待真实云 | P8 |
| L07 | 节点 Plan 执行 | `rke.cattle.io/v1/plan`、`capr/planner`、`managesystemagent` | partial | 已实现 `rke.cattle.io/v1` Plan 渲染与 `kcloude-agent` 引导模式（注册/拉取/写文件/执行命令/上报），单测与 API 模拟节点通过；真实 k3s/RKE2 安装执行未验收 | 单测 + API 模拟节点 | P8 |
| L08 | 集群配置分区 | `RKEClusterSpecCommon` | partial | 已实现 Etcd/ControlPlane/Worker/网络/仓库/升级/MachineSelector/Add-On 等 spec 校验与 Plan 配置/registries/附加清单渲染；`machineSelectorConfig` 未合并进 Plan，`agentEnvVars` 未注入 Agent manifest | 单测 + 本地运行时 | P8 |
| L09 | 版本升级与并发/drain | `management/k3sbasedupgrade`、`ClusterUpgradeStrategy` | partial | 已实现升级意图、条件 Upgrading/Upgraded、节点 Plan 更新与逐节点上报完成；本地模拟升级验收通过；控制面优先/worker 并发/按策略 drain 未实现 | 单测 + API 模拟节点 | P8 |
| L10 | 机器滚动替换与安全移除 | `capr/machinedrain`、`etcdmgmt` | partial | 已实现 forceDelete、缩容/配置变更移除记录、删除/缩容时调用 cluster drain（失败记警告）；`maxUnavailable` 滚动、etcd 成员安全移除未实现，真实节点动作未验收 | 单测 + API 模拟节点 | P8 |
| L11 | ETCD 快照 | `ETCDSnapshot*`、`capr/planner/{etcdcreate,etcdrestore,s3args}`、`snapshotbackpopulate` | partial | 已实现按需快照意图/列表/删除、恢复意图与节点回报回填；本地模拟验收通过；周期快照/保留/S3 上传下载/从快照建集群未实现，真实 etcd 未验收 | 单测 + API 模拟节点 | P8 |
| L12 | 证书轮换与自定义证书 | `RotateCertificates`、`planner/certificaterotation` | partial | 已实现轮换意图/generation/条件与节点回报回填；本地模拟验收通过；Plan 未下发节点侧轮换执行步骤，真实轮换未验收 | 单测 + API 模拟节点 | P8 |
| L13 | 加密密钥轮换 / KMS | `RotateEncryptionKeys`、`planner/encryptionkeyrotation` | partial | 已实现加密密钥轮换意图/条件与节点回报回填；本地模拟验收通过；节点侧执行与 KMS provider 未实现/未验收 | 单测 + API 模拟节点 | P8 |
| L14 | 集群模板 | `cluster_template_types.go`、`management/clustertemplate`、`cluster-template-enforcement` | implemented | 已实现模板/修订/问答/listquestions/fromTemplate/必填问答 422/成员绑定与强制模板开关；本地模板/修订/问答/创建/删除级联通过；非管理员强制路径与成员绑定待复验 | 单测 + 本地运行时 | P8 |
| L15 | 暂停、强制同步、供给日志 | `provisioningv2/provisioninglog`、`provisioning.cattle.io/sync` | implemented | 已实现 pause/resume/sync 注解动作与供给日志 SSE/JSON；本地运行时验收通过 | 单测 + 本地运行时 | P8 |
| L16 | 集群删除与云资源清理 | `provisioningv2/cluster/remove` | partial | 已实现 Removed/Removing 流程、按 pool drain 尝试、清理机器/Plan/Token/快照并调用 cluster 内部删除，Custom 集群删除本地验收通过；真实云资源清理未实现/未验收 | 单测 + 本地运行时（Custom） | P8 |
| L17 | 集群密钥与私有仓库 | `provisioningv2/secret`、`RegistryConfig` | implemented | 已实现 join token/Agent manifest 加密存储、registries 认证/TLS 配置渲染进 Plan；单测与本地 Plan 配置验收通过 | 单测 + 本地运行时 | P8 |
| L18 | unmanaged 节点 | `capr/unmanaged` | partial | 已实现 unmanaged 机器登记接口（managed=false）；仅代码/单测覆盖，未运行时验收 | 单测 | P8 |
| L19 | 节点 SSH / 密钥下载 | `api/steve/machine` | partial | 已实现机器 SSH 密钥下载接口与审计写入；未运行时验收，真实 SSH 未实现 | 单测 | P8 |
| L20 | Agent 环境变量与调度定制 | `ClusterSpec.agentEnvVars`、`dashboard/clusterregistrationtoken/agentvars` | partial | 已实现 `agentEnvVars` 校验/存储、`agentDeploymentCustomization` 接入 Agent manifest；`agentEnvVars` 尚未注入 Agent manifest，OrbStack 未逐项验收 | 单测 | P8 |
| L21 | 内嵌 CAPI | `embedded-cluster-api`、`clusterAPIConfig` | not-applicable | 按 Q6 不嵌入 CAPI；P8 由 `kcloude-provisioning` 自研控制器实现供给 | — | P8 |
| L22 | RKE1（nodepool、nodetemplate、rkeworkerupgrader、clusterprovisioner） | — | not-applicable | 不纳入 | — | — |
| L23 | Harvester 节点驱动 | `harvestercleanup` | not-applicable | 不纳入；返回「未实现」 | — | — |

### 5.12 M 托管集群与集群驱动、O 集群工具、P 平台级

P9 已实现 `kcloude-provisioning` 托管集群（AKS/EKS/GKE）与 Kontainer 驱动并通过单测与本地模拟云 API 运行时验收；真实云 API/凭据、真实云端 kubeconfig 与资源同步、真实云删除/导入/升级回滚、前端浏览器验收等未完成/未验收项见 `docs/PENDING_ACCEPTANCE.md`。

| ID | Rancher 能力 | v2.11.0 依据 | Kcloude 现状 | 分类 | 处置与目标 | 验收 | 阶段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| M01 | KontainerDriver（内置 + 动态 + 启停） | `kontainer_types.go`、`management/drivers` | implemented | 已实现内置 `aks`/`eks`/`gke` 幂等 seed、动态驱动 CRUD/元数据下载/校验和/刷新/启停/删除、内置删除 409、审计与 RBAC（`kontainerdrivers-manage`、`clusters-create` 只读）；单测与本地运行时验收通过（模拟元数据源） | 单测 + 本地运行时 | P9 |
| M02 | AKS 创建/导入/配置/升级/删除 | `management/aks`、`norman/customization/aks` | implemented | 已实现自研 REST 适配器（Azure AD + ARM）与托管集群创建/导入/伸缩/升级/刷新/删除、kubeconfig 加密回写、失败重试与升级回滚；模拟云 API 验收通过；真实 Azure 未验收 | 单测 + 本地运行时（模拟云） | P9 |
| M03 | EKS | `management/eks` | implemented | 已实现 SigV4 + EKS REST 与本地 STS 预签名 kubeconfig、节点组创建/伸缩、升级、刷新续期 Token、删除；模拟云 API 验收通过；真实 AWS 未验收 | 单测 + 本地运行时（模拟云） | P9 |
| M04 | GKE | `management/gke` | implemented | 已实现 Service Account JWT/OAuth + GKE REST 与节点池创建/伸缩、升级、刷新续期 Token、删除；模拟云 API 验收通过；真实 GCP 未验收 | 单测 + 本地运行时（模拟云） | P9 |
| M05 | 托管集群状态同步与命令式配置 | `dashboard/{hostedcluster,kubernetesprovider}`、`imperative-api-extension` | partial | 已实现托管集群状态/条件同步、generation、期望节点池/版本、`PUT` 更新与控制器下发；未实现独立 imperative API 扩展，配置字段未逐项对齐 CRD 全量表单 | 单测 + 本地运行时（模拟云） | P9 |
| M06 | operator 权限与云凭据下发 | `management/authprovisioningv2` | not-applicable | 按 Q7 不安装 operator chart；由 provisioning 控制器按集群引用解密云凭据并在内存使用，等价覆盖权限与下发 | 单测 + 本地运行时（模拟云） | P9 |
| M07 | 上游配置刷新 | `management/clusterupstreamrefresher`、`*-refresh` 设置 | implemented | 已实现 `aks-refresh`/`eks-refresh`/`gke-refresh` 周期刷新、手动 refresh、数据库原子 claim 与同步中 409、EKS/GKE Token 续期；模拟云 API 验收通过 | 单测 + 本地运行时（模拟云） | P9 |
| M08 | operator 生命周期 | `management/clusteroperator` | not-applicable | 按 Q7 不安装 operator chart；控制器作为 provisioning 后台任务运行，任务状态落库、失败重试有上限并写条件 | 单测 + 本地运行时（模拟云） | P9 |
| O01 | Monitoring | rancher-monitoring `106.0.0+up66.7.1-rancher.2` | implemented | 纳入 workload `cluster-tools` 统一入口；OrbStack 状态读取与 Docker Desktop 真实安装就绪通过；`/api/observability/stacks*` 委托兼容 | 单测 + 本地运行时 | P10 |
| O02 | Logging | rancher-logging `106.0.0+up4.10.0-rancher.1` | implemented | 统一安装/配置/卸载/删除 CRD；OrbStack 与 Docker Desktop 真实验证安装就绪、configure 升级、卸载保留 CRD、删除 CRD 后重装 | 单测 + 本地运行时 | P10 |
| O03 | Istio | rancher-istio `106.0.0+up1.22.1`、`istio-virtual-service-ui` | implemented | 统一安装/升级/卸载、Feature 默认开启、VirtualService/DestinationRule 页面与 CRUD；OrbStack 与 Docker Desktop 验证安装（关闭 Kiali）、资源 CRUD/kubectl 与 Feature 412；Kiali/真实流量未验收 | 单测 + 本地运行时 | P10 |
| O04 | OPA Gatekeeper | rancher-gatekeeper、rancher-gatekeeper-crd | implemented | 统一安装/配置/卸载、ConstraintTemplate/Constraint 页面与约束 API；OrbStack 与 Docker Desktop 验证安装、模板/约束 CRUD、无标签 Pod 拒绝/带标签放行、dryrun 更新与删除；Catalog 无 106.0.0 使用 104.0.1 | 单测 + 本地运行时 | P10 |
| O05 | NeuVector | neuvector `106.0.0+up2.8.5` | partial | 统一安装/状态/Launch 与 `/v1/tool-proxy` 代理已实现；OrbStack 验证 launch 票据与 Manager UI 代理 200；chart 内置 CA 在当前日期已过期导致 controller 未就绪、安装超时，完整安全能力待真实环境复验 | 单测 + 本地运行时（部分） | P10 |
| O06 | Longhorn | longhorn `106.0.0+up1.6.4` | partial | 统一安装（CRD chart 前置）/状态/Launch 与代理已实现；OrbStack 单节点 manager CrashLoopBackOff/前置条件不足导致安装超时，未验收存储与 UI Launch | 单测 + 本地运行时（部分） | P10 |
| O07 | Kubewarden | release-v2.11 无此 chart | 不适用 | not-applicable | — | — | — |
| O08 | Pipelines、多集群应用、Global DNS | 已移除 | 不适用 | not-applicable | — | — | — |
| P01 | webhook 校验/变更规则全集（27 个） | rancher-webhook v0.7.0 | 业务层部分覆盖 | partial | 建立规则→实现位置对照，逐条补齐 | 单测 | P7 |
| P02 | K8s API 代理与 impersonation | `pkg/impersonation`、`api/steve/proxy` | 已实现 | implemented | — | OrbStack | — |
| P03 | 聚合 API 与扩展白名单代理 | `api/steve/aggregation`、`managementapi/whitelistproxy` | 不适用 | not-applicable | — | — | — |
| P04 | 隧道与对端路由 | `tunnelserver`、`peermanager` | 单活隧道 | partial | 多活留待高可用设计 | 单测 | P7 |

### 5.13 控制器包逐包对应

| 控制器包（v2.11.0） | 矩阵行 |
| --- | --- |
| management/agentupgrade | D18 |
| management/{aks,eks,gke,drivers,authprovisioningv2,clusterupstreamrefresher,clusteroperator} | M01–M08 |
| management/auth | A01–A14、B03–B05、B09 |
| management/certsexpiration | I07 |
| management/cloudcredential | L01 |
| management/{cluster,clusterconfigcopier,clusterconnected,clusterdeploy,clusterstatus,clustergc} | D03–D07、D15 |
| management/clusterprovisioner、etcdbackup、nodepool、nodetemplate、rkeworkerupgrader | L22（RKE1） |
| management/clusterstats | D17 |
| management/clustertemplate | L14 |
| management/feature、settings | J01、J02 |
| management/imported、importedclusterversionmanagement、k3sbasedupgrade | D01、D02、D11、L09 |
| management/node | D09 |
| management/rbac | B06 |
| management/secretmigrator | L17（内部迁移机制） |
| management/usercontrollers | A12 |
| dashboard/{apiservice,chart,clusterindex} | F19、G01 |
| dashboard/clusterregistrationtoken | D02、L05、L20 |
| dashboard/cspadaptercharts、mcmagent、plugin | J13、O08、G06（不纳入） |
| dashboard/{fleetcharts,systemcharts} | G09、G10 |
| dashboard/helm | G01、G02、G08 |
| dashboard/{hostedcluster,kubernetesprovider} | M05 |
| dashboard/scaleavailable | D19 |
| provisioningv2/{cluster,provisioningcluster,provisioninglog,managedchart,machineconfigcleanup,secret} | L04–L08、L15–L17、L21 |
| provisioningv2/{fleetcluster,fleetworkspace} | G09 |
| provisioningv2/harvestercleanup | L23 |
| capr/*（12 个包） | L04–L07、L10–L13、L18 |
| managementuser/{cavalidator,clusterauthtoken} | D23 |
| managementuser/certsexpiration | I07 |
| managementuser/healthsyncer | E13 |
| managementuser/machinerole、nodesyncer | D08、D09 |
| managementuser/networkpolicy | C08 |
| managementuser/nsserviceaccount、rbac | B06、B11 |
| managementuser/resourcequota | C06、C07 |
| managementuser/secret | B11（系统账号密钥） |
| managementuser/snapshotbackpopulate | L11 |
| managementuser/windows | E12 |
| managementagent/{dnsrecord,endpoints,externalservice} | F04 |
| managementagent/{ingress,ingresshostgen} | F02、F16 |
| managementagent/nslabels | C03 |
| managementagent/{nsserviceaccount,podresources,targetworkloadservice,workload} | B11、E14、E01 |

## 6. 内置角色覆盖对照（Rancher v2.11.0）

- Rancher GlobalRole（14）：clusters-create、nodedrivers-manage、kontainerdrivers-manage、users-manage、roles-manage、authn-manage、settings-manage、features-manage、clustertemplates-create、clustertemplaterevisions-create、view-rancher-metrics、admin、user、user-base；另 restricted-admin 与 fleetworkspace-admin/member/readonly。
  - Kcloude 已有：admin、user、users-manage、roles-manage、authn-manage、settings-manage、catalog-manage、fleetworkspaces-manage、fleetworkspace-admin/member/readonly。
  - **缺 9 个**：restricted-admin、user-base、clusters-create、nodedrivers-manage、kontainerdrivers-manage、features-manage、clustertemplates-create、clustertemplaterevisions-create、view-rancher-metrics。
  - Kcloude 额外（旧模型遗留）：developer、viewer、standard-user。
- Rancher RoleTemplate（45）：见 `pkg/data/management/role_data.go`。
  - Kcloude 已有：cluster-admin、cluster-owner、cluster-member、clusterroletemplatebindings-manage/view、nodes-manage/view、projects-create/view、storage-manage、project-owner、project-member、read-only、admin、edit、view、workloads-manage。
  - **缺 16 个**：backups-manage、clustercatalogs-manage/view、create-ns、workloads-view、ingress-manage/view、services-manage/view、secrets-manage/view、configmaps-manage/view、persistentvolumeclaims-manage/view、serviceaccounts-manage/view、projectroletemplatebindings-manage/view、project-monitoring-readonly、monitoring-ui-view、events-view。navlinks-manage/view 属 UI 扩展，不纳入。

## 7. Kcloude 独有功能处置表（细化）

依据：同类功能重叠部分改为 Rancher 逻辑，旧数据不迁移。「改为 Rancher 逻辑」一列是执行时必须删除或改造的具体对象；逐项的文件、路由、表、前端与引用方证据见 §7.1。

| # | Kcloude 功能 | 改为 Rancher 逻辑（下线/改造） | 保留 | 阶段 |
| --- | --- | --- | --- | --- |
| 1 | 自有 GitOps（`/delivery/gitops`） | 删除 `gitops.go`、`gitops_loop.go` 的同步引擎与 `diff/sync/rollback` 动作、表 `delivery_gitops_apps`、页面与菜单、RBAC 别名 `gitops-apps → gitrepos`、网关 `developerWritePrefixes` 中的 `/api/delivery/`。不要误删 Fleet API 组的 `gitrepos` 规则 | 无（本地 Git 支持无法映射到 Fleet，随引擎下线） | P4b |
| 2 | 发布管理（`/delivery/releases`） | `releaseRollbackAction`、`releasePauseAction` 与创建发布时的镜像更新，改为调用工作负载模块的接口（回滚到版本、暂停）；`release_loop.go` 保留为只读状态同步 | 发布台账表 `delivery_releases`、页面、日志动作 | P4b |
| 3 | HPA 本地评估 | 删除 `evaluate` 动作、`hpaAutoEvaluateLoop`、`collectHPAMetric`、`applyHPAScale`、`metrics` 策略字段与评估写入的状态字段；前端去掉「评估」与创建后自动评估 | 表 `config_hpas` 作为原生 HPA 的同步与 CRUD 保留（一表两用，不能整表删） | P4b |
| 4 | 告警本地评估引擎 | `pipeline.go` 中 `engine=kcloude` 的评估与规则测试；规则只以 PrometheusRule 存在 | 告警事件历史（数据源 Alertmanager） | P5 |
| 5 | 通知渠道与告警发送 | `services/system/notify.go` 的告警发送改为 Alertmanager Receiver/Route | 非告警类平台通知；附加 Receiver 类型 | P5 |
| 6 | 巡检任务、自定义安全扫描 | 两者各 6 项硬编码检查（无规则 id），并入 ClusterScan 模型：调度、运行、报告、保留、告警按 Rancher；改用调用者身份（现用平台身份） | 检查规则作为「自定义 Benchmark」 | P6 |
| 7 | 卷快照备份策略 | 只对齐流程层：按需执行、周期计划、保留份数（现为自由文本）、恢复的参数与状态语义向 Rancher 备份看齐 | PVC 快照备份本身（表 `ops_backups`、页面） | P6 |
| 8 | 审计日志与审计转发 | 审计级别、格式、字段与脱敏、留存按 Rancher；补齐覆盖（§9） | 审计查询 API、ES 检索、转发 | P7 |
| 9 | 外部 Prometheus 接入 | 降为可选回退 | 保留 | P5 |
| 10 | 成本计量/账单/发票、工单 | — | 全部保留 | — |
| 11 | MFA、登录限流、密码策略、License、日志 MySQL 回退与 ES 检索 | — | 全部保留 | — |

### 7.1 证据：C1–C6 逐项清单


来源：2026-12-26 只读盘点，路径相对 `kcloude/`。

#### 自研 GitOps（kcloude-delivery）

| 项 | 内容 |
|---|---|
| 后端文件 | `services/delivery/cmd/server/gitops.go`（672 行）、`gitops_loop.go`（111 行）、`k8s.go`（共用 helper，242 行）、`main.go:17-34`（资源定义） |
| 路由 | CRUD `/api/delivery/gitops-apps[...]`（`crud.go:414-422`）；动作 `POST /api/delivery/gitops-apps/:id/diff`、`/sync`、`/rollback`（`main.go:29-33`） |
| 后台循环 | `startGitOpsAutoSync`（`gitops_loop.go:32-47`）：`GITOPS_SYNC_INTERVAL` 默认 5m、最小 1m、`0` 关闭（`:18-29`），启动后等 45s（`:40`）；`runAutoGitOpsSync`（`:50-111`）遍历 `autoSync != false` 的记录，整轮 15m、单应用 3m（`:51,88`），逐条 `performGitOpsSync` 后写回 |
| 引擎做什么 | `materializeGit` 直接 `exec` 系统 `git` clone/checkout（`gitops.go:120-168`；`exec.CommandContext` `:134,150,162`）；本地路径需 `GITOPS_ALLOW_LOCAL=1`（`:30-45`）；`loadGitManifests` 解析 YAML（`:213`）；`applyManifest` 走 dynamic client（diff 时 dry-run）（`:367`）；`pruneGitOpsResources` 删除"上次应用过、本次 Git 已不存在"的资源（`:400-431`）；`performGitOpsSync`（`:433-549`）：逐个 apply → 健康度只看 Deployment 就绪（`:490-509`）→ 可选 prune（`:511-521`）→ 写回 `appliedResources/syncedCommit/previousRevision/sync/health/lastSyncAt/lastAppliedCount/lastSyncErrorCount`；回滚 = 用 `previousRevision` 重新同步（`:575-598`）；diff = dry-run 与 live 深比较（`:600-671`）；系统命名空间禁止写入（`:358,376`）。未见 Helm/Kustomize 处理 |
| 表 / `data` 字段 | `delivery_gitops_apps`（`01_schema.sql:515-525`；identity `cluster/namespace/name`）：`name, cluster, namespace, repo, path, revision, autoSync(默认 true), prune(默认 true), untrusted(默认 !管理员), sync, health, appliedResources(Hidden), syncedCommit, previousRevision, lastSyncAt, lastAppliedCount, lastSyncErrorCount, updated` |
| 前端 | 页面 `apps/web/src/pages/delivery.jsx` 的 `GitOps`（`:18-101`）：`ServerTable module="delivery" resource="gitops-apps"`（`:82-83`）；行操作 查看差异对比(diff)/编辑/同步(sync)/回滚到上一提交(rollback)/查看 YAML/删除（`:70-72`）；路由 `/delivery/gitops`（`App.jsx:112`）；菜单「Kcloude GitOps（自有）」（`menu.jsx:126`）。API 仅用通用 `api/client.js`（`createResource/updateResource/removeResource/runResourceAction`，无专用 client 函数） |
| 副作用 / 其他引用 | 同步后 `TriggerClusterSync`（`gitops.go:561`）；Redis 失效键 `kcloudde:crud:delivery_gitops_apps:ver`（`gitops_loop.go:108-109`）；网关通用审计（非 GET）；RBAC 别名 `gitops-apps → gitrepos`（`services/auth/internal/rbac/permission.go:43`），内置角色规则含 `"gitrepos"`（`builtin.go:14,322`；`:164,178,196` 的 gitrepos 属 Fleet API 组，勿误删）；`developerWritePrefixes` 含 `/api/delivery/`（`services/gateway/cmd/server/authorize.go:50`）；作用域 `delivery → project`（`permission.go` `resourceScope`）；通用集群清理（`main.go:24` ClusterScoped）；`invalidateResourceCache` 表清单（`services/cluster/cmd/server/main.go:1947`）。Agent informer：无专用 |

#### 发布管理（kcloude-delivery）

| 项 | 内容 |
|---|---|
| 后端文件 | `services/delivery/cmd/server/release_loop.go`（146 行）；发布逻辑在 `k8s.go`：`releaseScope :30`、`releaseRevision :41`、`releaseValidateCreate :48`、`releaseBeforeCreate :67`、`releaseRollbackAction :106`、`releasePauseAction :154`、`releaseLogsAction :197`；`main.go:35-53` 资源、`migrateReleaseIdentity :57-89`（启动时改 `identity_key` 生成表达式） |
| 路由 | CRUD `/api/delivery/releases[...]`（`BeforeUpdate` 一律拒绝「发布记录是历史存档」`main.go:49-51`）；动作 `POST /api/delivery/releases/:id/logs`、`/rollback`、`/pause`（`:52-56`） |
| 后台循环 | `startReleaseReconcileLoop`（`release_loop.go:22-38`）：默认 30s（`RELEASE_RECONCILE_INTERVAL`，最小 10s），启动后等 30s；`reconcileReleases`（`:40-135`）：读 Deployment 镜像与状态；live 镜像 ≠ 记录镜像 → 标「已被取代」（`:94-101`）；「发布中/已回滚到此版本」就绪 → 「已发布」并写 `progress/finishedAt`（`:118-127`）。**只读** K8s |
| K8s 操作 | 创建发布 = 改 Deployment `containers[0].image` 并 Update（`k8s.go:87-88`）；回滚 = 把镜像改回记录值 + Update（`:126-127`）；暂停 = 翻转 `deployment.spec.paused` + Update（`:173-174`）；日志 = 读 Pod 日志（`:197`）。**没有 scale、没有 rollout restart**；`strategy` 只是记录/筛选字段（仅出现在 `main.go:40` 的 Filter），未见按策略执行的不同代码路径 |
| 表 / `data` 字段 | `delivery_releases`（`01_schema.sql:526-536`；identity `cluster/namespace/name(app)/revision`）：`app, namespace, cluster, revision, image, status(发布中/已发布/已回滚到此版本/已暂停/已被取代), progress, operator, time, finishedAt, rollbackAt, rollbackBy, pausedAt, supersededAt, strategy` |
| 前端 | `delivery.jsx` 的 `Releases`（`:103-225`）：`ServerTable module="delivery" resource="releases"`（`:211`）；「创建发布单」Modal（`:213`）；行操作 暂停/恢复(pause)、回滚、日志（`:174-175`）；路由 `/delivery/releases`（`App.jsx:113`）；菜单「Kcloude 发布（自有）」（`menu.jsx:127`） |
| 副作用 / 其他引用 | `TriggerClusterSync`（`k8s.go:103`）；Redis 键 `kcloudde:crud:delivery_releases:ver`（`release_loop.go:132-133`）；RBAC 别名 `releases → releases`（`permission.go:43`），内置规则 `"releases"`（`builtin.go:14,322`）；`readOnlyPostActions` 含 `logs`（`permission.go:9`）；通用集群清理；`invalidateResourceCache`（`main.go:1947`）。注意 C1 与 C2 共用同一服务与 `k8s.go` 的 `fieldText` helper |

#### HPA 本地评估（kcloude-config）

| 项 | 内容 |
|---|---|
| 后端文件 | `services/config/cmd/server/main.go`：`evaluateHPA :155`、`evaluateAllHPAs :274`、`hpaAutoEvaluateLoop :334`、`start()` 中 `go hpaAutoEvaluateLoop(conn)` `:364`、`hpas` 资源 `:406-423`；`k8s.go`：`collectHPAMetric :49`、`applyHPAScale :157`、`hpaBeforeUpdate :590`、`applyNativeHPA :647`、`liveTargetReplicas :764`、`deleteKubeHPA :785` |
| 路由 / 动作 | CRUD `/api/config/hpas[...]`；动作 `POST /api/config/hpas/:id/evaluate`（`main.go:421`） |
| 后台循环 | `hpaAutoEvaluateLoop`：每 30s（`HPA_EVAL_INTERVAL`，最小 1s，`main.go:335-339`）调 `evaluateAllHPAs`（全表，整轮 2m、单条 15s，`:274-331`） |
| 语义 | 平台侧按 `data.metrics[]`（`type/threshold/targetReplicas`）读真实指标做阈值判断；超阈值 → 目标副本 = 命中规则最大值，夹在 `[min,max]` → `applyHPAScale` **直接改 `Deployment.spec.replicas`**（`k8s.go:157-183`）；无真实数据的指标跳过。同时又创建/更新原生 `autoscaling/v2` HPA（`applyNativeHPA`，注释自述"不替代 Kubernetes 控制器状态"），两套机制可能互相拉扯 |
| 写入的 DB 字段 | `evaluatedAt`、`current`、`status`(Scaling/Stable)、`lastScaleAt`、`lastScaleFrom`、`lastScaleTo`、`lastScaleReason`（`main.go:226-247,258`）。表 `config_hpas`（`01_schema.sql:251-261`；identity `cluster/namespace/name`）；其余字段：`name, namespace, cluster, target, min, max, metrics[], type` |
| 前端 | `apps/web/src/pages/config.jsx` 的 `Autoscaling`（`:319-589`）：`evaluateHpa → runResourceAction('config','hpas',row,'evaluate')`（`:377-379`）；创建/更新后自动评估（`:424-430`）；`ServerTable module="config" resource="hpas"`（`:524`）；路由 `/config/autoscaling`（`App.jsx:85`）；菜单「弹性伸缩」（`menu.jsx:75`） |
| Agent informer | 监听 `autoscaling/v2 horizontalpodautoscalers`（`services/agent/cmd/agent/informers.go:45`），能力名 `"hpa"` |
| 保留 vs 退役 | `config_hpas` 同时是集群同步表（cluster 服务同步时写入，`kubeHPA` 结构 `services/cluster/cmd/server/main.go:450`；删除记录会删集群对象 `services/config/cmd/server/main.go:418-419`）。**只应退役** `evaluate` 动作 + 循环 + `metrics` 策略字段 + 原生 HPA 双写里与 Rancher 冲突的部分；同步与 CRUD 保留 |
| 其他引用 | RBAC 别名 `hpas → horizontalpodautoscalers`（`permission.go:30`），内置规则（`builtin.go:12,320`）；Redis 键 `kcloudde:crud:config_hpas:ver`（`main.go:352`）；通用集群清理 |

#### 巡检任务（kcloude-ops）

| 项 | 内容 |
|---|---|
| 后端文件 | `services/ops/cmd/server/inspect.go`（249 行）、`scheduler.go`（147 行）、`main.go:46-61`（资源）、`:120-122`（启动调度器） |
| 表 / `data` 字段 | `ops_inspections`（`01_schema.sql:504-514`；identity `cluster/name`）：`name, cluster, schedule(5 段 cron), status(完成/有警告/需关注), lastRun, duration, passed, warnings, failed, lastDetails[], lastItems` |
| 规则集结构 | **没有规则 id / 分类**：6 项检查硬编码在 `collectInspectionItems`（`inspect.go:59-165`）——节点就绪、节点资源压力、异常 Pod、重启超过 10 次的 Pod、未就绪 Deployment、未绑定 PVC；每项产出 `inspectionItem{scope, status(passed/warning/failed), detail}` |
| 如何执行 | `performInspection`（`:166-229`）用 `ClientsForCluster`（**平台身份**，非调用者身份，`:61`）列资源 → 汇总 → 写回字段。触发：动作 `POST /api/ops/inspections/:id/run`（`runInspectionAction :231`；注册 `main.go:95`）；`report` 动作返回文本行（`main.go:61-94`）；调度器 `runDueInspections`（`scheduler.go:75-114`，60s 超时） |
| 调度器 | `startInspectionScheduler`：30s tick（`scheduler.go:18-35`），`cron.ParseStandard` 判断 `(since, now]` 内是否到期（`:66-73`） |
| 路由 | CRUD `/api/ops/inspections[...]` + `run`、`report` |
| 前端 | `apps/web/src/pages/ops.jsx` 的 `Inspection`（`:75-155`）：`ServerTable module="ops" resource="inspections"`（`:144`）；「创建巡检任务」Modal（`:146`）；路由 `/ops/inspection`（`App.jsx:110`）；菜单「巡检任务」（`menu.jsx:118`） |
| 其他引用 | RBAC 别名 `inspections → inspections`（`permission.go:42`），内置规则（`builtin.go:17,325`）；网关与 RBAC 的 `readOnlyPostActions` 含 `report`（`services/gateway/cmd/server/authorize.go:34`；`permission.go:10`）；Redis 键 `kcloudde:crud:ops_inspections:ver`（`scheduler.go:110`）；通用集群清理；`invalidateResourceCache`（`main.go:1946`） |

#### 自研安全扫描（kcloude-auth）

| 项 | 内容 |
|---|---|
| 后端文件 | `services/auth/cmd/server/scan.go`（323 行）：`scanCheck :21`、`listScanClusters :30`、`scanSystemNamespace :64`、`replaceScanChecks :69`、`scanClusterChecks :97`、`runSecurityScan :265`；资源 `checks` `main.go:399-409` |
| 路由 | `POST /api/security/scan`（`main.go:994-995`）；CRUD `/api/security/checks[...]`（无动作） |
| 后台循环 | **不存在**（`runSecurityScan` 只被 HTTP handler 调用） |
| 表 / `data` 字段 | `security_checks`（`01_schema.sql:449-459`；identity `target/item`）：`category, item, target(集群), severity(高危/中危/低危), status(Fail/Warn/Pass), finding, suggestion, scannedAt` |
| 规则 | **无规则 id**：每集群 6 项硬编码于 `scanClusterChecks`——集群连通性检查(集群安全/高危, `:98-115`)、特权容器与宿主机命名空间检查(Pod 安全/高危)、容器镜像标签检查(镜像安全/中危)、容器 Root 用户检查(Pod 安全/中危, `:200-213`)、容器资源限制检查(资源配置/中危)、命名空间网络策略检查(网络安全/低危, `:232-260`)。每次扫描整体替换该集群的行（`:69-95`），并删掉已移除集群的残留（`:282`） |
| 前端 | `apps/web/src/pages/security.jsx` 的 `SecurityChecks`（`:410-465`）：`postJson('/security/scan')`（`:425`）；`ServerTable module="security" resource="checks"`（`:461`）；路由 `/security/checks`（`App.jsx:100`）；菜单「安全检查」（`menu.jsx:96`）；非管理员隐藏（`layout/AppLayout.jsx:192`） |
| 其他引用 | 网关 `adminOnlyReadPrefixes` 含 `/api/security/checks`（`services/gateway/cmd/server/authorize.go:59`）；RBAC 特例 `/api/security/scan → securitychecks create, ScopeCluster`（`permission.go:114-115`）；别名 `checks → securitychecks`（`:32`），内置规则 `"securitychecks"`（`builtin.go:33`）；集群清理时随集群删除（`cluster_cleanup.go:60`）；集群列表来源 `GET /api/cluster/clusters`（`scan.go:30-60`） |

#### 卷快照备份策略（kcloude-ops）

| 项 | 内容 |
|---|---|
| 后端文件 | `services/ops/cmd/server/backup.go`（547 行）、`scheduler.go:116-147`（`runDueBackups`）、`main.go:26-45`（资源）、`:123-143`（`GET /api/ops/backup-repository`） |
| 表 / `data` 字段 | `ops_backups`（`01_schema.sql:493-503`；identity `cluster/namespace/name`）：`name, cluster, namespace("全部"=所有命名空间, backupNamespaceScope :167-176), schedule(5 段 cron), retention(自由文本 "7 天/30d/2 周/永久", parseRetentionDays :82-100), status(含 Paused), lastBackup, nextBackup(nextBackupTime :63-73), lastRunAt, lastResult, lastSnapshots, lastBatch, lastPruned, size, lastRestore, lastRestoreResult, lastRestoreAt, lastRestoredPVCs` |
| 路由 / 动作 | CRUD `/api/ops/backups[...]`；动作 `run`（`runBackupAction :396`）、`restore`（`restoreBackupAction :409`）、`toggle`（`toggleBackupAction :538`）（注册 `main.go:40-44`）；`GET /api/ops/backup-repository`（`main.go:123`） |
| 调度 | 与巡检共用 `startInspectionScheduler` 的 30s tick（`scheduler.go:18-35`）；`runDueBackups` 跳过 `Paused`、cron 到期即 `startBackupJob`，上一轮未结束则跳过（`:116-147`） |
| 一次运行 | `run` → `startBackupJob`（`:360`）后台执行 → `performBackup`（`:224-338`）：`ClientsForCluster`（平台身份）列 PVC → 每个 PVC 建一个 `snapshot.storage.k8s.io/v1 VolumeSnapshot`，标签 `kcloudde.io/backup=<策略>`、`kcloudde.io/backup-batch=<unix>`（`:30-35,249-274`）→ 等 `readyToUse`（`:295`，≤2 分钟）→ 按 retention 删旧快照（`:314-321`，`pruneBackupSnapshots :192-211`）→ 写统计（`:328-335`）。任务超时 10m（`:38`）。是否指定 `volumeSnapshotClassName` 未核实 |
| 一次恢复 | `restore`（`:409-536`）：找最新批次快照，为每个源 PVC 新建 PVC `<pvc>-r-<batch>`（`dataSource` = VolumeSnapshot，标签 `kcloudde.io/restored-from`，`:480-516`）；已存在的 PVC 跳过、不覆盖（`:504`） |
| 前端 | `ops.jsx` 的 `Backup`（`:16-74`）：`ServerTable module="ops" resource="backups"`（`:56-57`）；创建表单 name/namespace/cluster/schedule/retention（`:64-68`）；行操作 run/restore/toggle（`:48`）；路由 `/ops/backup`（`App.jsx:109`）；菜单「备份恢复」（`menu.jsx:117`） |
| 其他引用 | RBAC 别名 `backups → backups`（`permission.go:42`），内置规则（`builtin.go:17,325`）；`/api/ops/backup-repository → backups get, ScopeProject`（`permission.go:128-129`）；Redis 键 `kcloudde:crud:ops_backups:ver`；通用集群清理。`cluster.jsx` 集群运维台账里的「备份恢复」统计（`:546,605`）统计的是 `cluster_ops` 记录，与本功能无关 |


## 8. 设置与 Feature Flag 对照

- Kcloude 20 个设置键、消费方与是否生效：见 §8.1。
- Rancher 156 个设置键：见附录 A；Kcloude 明确不实现的部分（RKE1、Harvester、UI 扩展、MCM、遥测、CSP adapter）已在附录 A 备注。
- Kcloude 没有通用 Feature Flag 机制。与功能开关相关的事实只有：`mfa` 设置键（唯一真正的平台级开关）、许可证到期门控、Fleet/Observability 的 chart values 级别开关、RBAC 中悬空的 `features` 权限名、前端「未接入」的禁用开关。

### 8.1 Kcloude 设置键（20 个）

| 设置键 | 是否生效 | 说明 |
| --- | --- | --- |
| platformName | 生效（仅 UI） | 品牌名显示 |
| defaultCluster | 生效（UI） | 默认集群 |
| sessionTimeout | 生效 | 登录与 SSO 的 Token TTL |
| auditRetention | 生效，默认值不一致 | UI 显示 365 天，未保存时 Go 返回 0 = 永不清理 |
| autoRefresh | 生效（UI） | 自动刷新 |
| passwordPolicy | 生效 | 初始 admin 密码仍用硬编码规则 |
| mfa | 生效，默认值不一致 | UI 默认开，未保存时实际不强制 |
| oidc、oidcIssuer | 存了但没人用 | UI 标注「未接入」 |
| ldap、saml | 存了但没人用 | 真实登录走 `security_auth_configs` |
| admission | 存了但没人用 | 无任何读取 |
| apiTokens | 存了但没人用 | 遗留键，Token 实际在 `system_token_secrets` |
| notifyChannels | 生效 | 通知渠道 |
| webhookUrl | 生效 | 网关写操作投递 |
| license | 部分生效 | 仅到期状态被强制 |
| auditForward、auditForwardType、auditForwardUrl | 生效 | 只覆盖网关审计路径 |
| systemNamespaces | 生效（隐藏设置） | 无前端，只能通用 CRUD 写入 |

## 9. 审计差距

Rancher：所有经 Rancher 的请求按级别（0–3）以 JSON 行写入审计日志文件，含授权拒绝的请求，带头部剔除与 Secret 脱敏，留存由 maxage/maxbackup/maxsize 控制。

Kcloude：

1. 两条写入路径行为不同：网关走 Kitex `WriteAudit`（MySQL + ES + Kafka + 转发），其他服务走 `POST /internal/audit` 只进 MySQL。
2. 授权拒绝（401/403）直接 Abort，不记录。
3. kubeconfig 直连代理与 Agent 公共入口不审计：kubectl 直改、exec 终端、集群 shell 无记录。
4. 资源级审计覆盖不全：网关只记方法 + 路径；workload/network/storage/config 的专用写路径无资源级记录，network 模块零审计。
5. 无脱敏：拒绝响应体与内部审计原样入库。
6. 留存默认值前后端不一致；ES 不清理。

## 10. 复核结果汇总

静态复核（只读源码，未运行测试或集群命令）。证据全文见附录 C、D。

| 范围 | 项数 | 确认 | 部分属实 | 不属实 |
| --- | --- | --- | --- | --- |
| 认证 / RBAC / Project / 导入集群 | 19 | 13 | 5 | 1（过期 Token 清理任务不存在） |
| 资源 / 应用 / Fleet | 15 | 9 | 6 | 0 |
| 可观测性 | P5 子计划 Task 1–10 | Task 1–9 代码完成 | Task 10 未做 | 无真实验收记录（2026-12-27 已补做，见 11.1） |

资源 / 应用复核发现的风险（均已在对应行标注）：

1. HPA 本地评估循环与原生 HPA 抢写副本数；无缩容逻辑、无开关（F13）。
2. Fleet 的 correct-drift 只是切换开关，不是立即纠正漂移（G03）。
3. Deployment 回滚接受但忽略 `revision`；无暂停；表单不能加 sidecar（E01）。
4. 工作负载页「YAML 导入」没有 dry-run；diff 是朴素 JSON 比较（E09）。
5. 只写数据库的 scale/restart/rollback 分支目前不可达，是潜伏的假成功路径（E01）。
6. `terminal` 动作名不副实，只是一次性只读命令（E02）。
7. Secret 明文读取靠「config 模块写权限」与角色名约定把关（F12）。
8. StorageClass 切换默认类非原子；只配 IO 指标会生成没有 metrics 的 HPA（F09、F13）。
9. 同一集群可被注册到多个 Fleet workspace（G03）。
10. Helm 的 wait/timeout/create-namespace 写死，Rancher 的 16 项操作选项缺失（G02）。

未能确定：`RedactKubernetesObject` 是否剔除 status 等只读字段；`helmBeforeDelete` 是否在直接删记录时卸载 release；从集群同步的 HPA 记录是否会被本地循环接管；CronJob 挂起/恢复按钮是否存在。

## 11. 主要缺口与风险

1. 新增范围（L、M、O、I01–I03、J08、J11）全部缺失，且大多没有真实环境验收。
2. 权限模型有四处与 Rancher 不同：Token 的 scope 是角色名列表；新用户默认全局角色没有应用；内置角色不全；管理员操作下游集群不走 impersonation。另有一个隐患：`resourceScope` 对未识别模块默认返回全局授权（B16），新增模块前必须先改成默认拒绝。后续新功能都建在这个底座上，应尽早修。
3. 两套评估机制并存且无开关：HPA 本地评估直接改副本数并与原生 HPA 抢写；告警本地评估与 PrometheusRule 并存。按处置表在 P4b、P5 下线。
4. 审计盲区与无脱敏是合规风险（§9）。
5. P5 代码未经真实集群验收；卸载监控/日志组件会删除整个系统命名空间，有破坏性风险。
6. 独有功能改造会整体下线自有 GitOps；发布管理与 HPA 只下线重叠部分。
7. 集群删除漏清理 fleet 与 system（D26），仅 Agent 模式集群拿不到 kubeconfig，三份 Helm 封装重复。

### 11.1 更新（2026-12-27，P5 收尾后）

以上第 10、11 节是 P5 之前的静态复核结论；下列条目在 P5 收尾中已经有变化，矩阵行已同步更新：

- B16 已修：`knownAPIModules` 白名单，未登记模块默认拒绝（单测 `TestUnknownModuleDefaultsToDeny`）。
- D26 已修：删除集群时清理 fleet 与 system 的数据。
- 告警本地评估已下线，告警统一为 PrometheusRule + Alertmanager 模型（H04、H05、H07）。
- P5 已在 OrbStack 上完成真实验收（见 `RANCHER_BUSINESS_ALIGNMENT_PLAN.md` 8.0）：H01–H12 均为 implemented；H07 的企业微信 / Slack / PagerDuty 渠道未端到端验证。
- 组件卸载不再删除系统命名空间：只卸载主 chart，保留 CRD 与用户自定义资源（H11）。
- 遗留到后续阶段：E14 的 Pod 端口代理（P7）；C08 的集群级 `enableNetworkPolicy` 开关已在 2026-12-30 补齐（单测 + Docker Desktop 运行时）；`cluster-member` 的 `logs` / `logginginstances` 只读权限已在 P4b 补齐。
- P6 已在 OrbStack 上完成真实验收，并追加真实 MinIO、k3d/k3s CIS、CSI hostpath VolumeSnapshot、全量备份恢复与证书到期 Webhook 通知验收（见 `RANCHER_BUSINESS_ALIGNMENT_PLAN.md`「P6 实施进度」）：C11、F17、H13、I01、I02、I03、I07 更新为 implemented；I04、I06 并入自定义 Benchmark；I05 真实 VolumeSnapshot 与跨命名空间恢复已验证。验收资源已清理；残余限制为真实 rke2 未验证、k3s 标准扫描 132 项全部 fail 未逐项分析、外部通知渠道需真实凭据。

## 12. 外部依赖与验收边界

| 依赖 | 状态 |
| --- | --- |
| rancher-webhook v0.7.0 | 已克隆 |
| rancher-charts release-v2.11（稀疏，11 个 chart 目录） | 已克隆；rancher-gatekeeper(+crd)、harvester-*、rancher-csp-adapter 在分支中但未检出 |
| rancher-backup-restore-operator v7.0.0 | 已克隆 |
| rancher-cis-operator v1.4.0 | 已克隆；扫描逻辑另有 `rancher/security-scan` v0.6.0，未克隆 |
| rancher-dashboard v2.11.0（稀疏） | 已克隆 |
| KDM 数据（`releases.rancher.com/.../data.json`） | P8 设计时获取 |
| 第二个本地集群 | P4b 多集群验收时用 OrbStack 新建 |
| 云/虚拟化/托管集群真实环境 | 无，相关功能标注「已实现、未真实验收」 |
## 附录 A Rancher v2.11.0 设置表（156 键）

来源：`pkg/settings/setting.go`。「备注」列是 Kcloude 明确不实现的部分。

来源：`pkg/settings/setting.go`（156 个 `NewSetting("…")`），`pkg/settings/agent_customization.go`（仅提供 4 个默认值常量，不含设置键），`pkg/auth/settings/settings.go`（5 个占位 `newSetting`，**不是独立键**，在 `setting.go:390-396` 的 `init()` 中绑定到同名的 5 个真实设置）。

机制说明：
- `NewSetting(name, def)` 把设置注册进全局 map（`setting.go:496-503`）；`Get()` 无 provider 时返回 Default，有 provider 时读 Setting CR（`setting.go:461-467`）。
- 环境变量默认值：5 个键直接用 `os.Getenv` 作默认（表中“备注”列标 **ENV**）。
- `InjectDefaults`（`setting.go:31,398-412`）可在启动时用 JSON 覆盖任意键的默认值。
- 行号为 `pkg/settings/setting.go` 的行。

| # | 设置键 | 默认值 | 用途 | 备注 |
|---|---|---|---|---|
| 58 | agent-image | rancher/rancher-agent:head | rancher-agent 镜像 | |
| 59 | agent-rollout-timeout | 300s | agent 滚动更新超时 | |
| 60 | agent-rollout-wait | true | 滚动更新时是否等待 agent 就绪 | |
| 62 | agent-tls-mode | strict（升级安装默认 system-store） | 渲染 cluster/node agent 清单时转成 STRICT_VERIFY | `WithDefaultOnUpgrade`（:506-510） |
| 63 | auth-image | ToolsSystemImages.AuthSystemImages.KubeAPIAuth | kube-api-auth 镜像 | |
| 64 | authorization-cache-ttl-seconds | 10 | 授权缓存 TTL | |
| 65 | authorization-deny-cache-ttl-seconds | 10 | 拒绝结果缓存 TTL | |
| 66 | azure-group-cache-size | 10000 | Azure AD 组缓存大小（`pkg/auth/providers/azure`） | |
| 67 | cacerts | "" | 下发给 agent 的 CA 证书 | |
| 68 | cli-url-darwin | https://releases.rancher.com/cli/v1.0.0-alpha8/rancher-darwin-amd64-…tar.gz | 下载 rancher CLI 的地址 | |
| 69 | cli-url-linux | https://releases.rancher.com/cli/…/rancher-linux-amd64-…tar.gz | 同上 | |
| 70 | cli-url-windows | https://releases.rancher.com/cli/…/rancher-windows-386-…zip | 同上 | |
| 71 | cluster-controller-start-count | 50 | cluster controller 并发启动数（`pkg/clustermanager`） | |
| 72 | engine-install-url | https://releases.rancher.com/install-docker/27.5.sh | 节点安装 Docker 的脚本 | **RKE1**（docker engine） |
| 73 | engine-iso-url | https://releases.rancher.com/os/latest/rancheros-vmware.iso | RancherOS ISO | **RKE1** |
| 74 | engine-newest-version | v17.12.0 | 允许的最新 Docker 版本 | **RKE1** |
| 75 | engine-supported-range | ~v1.11.2 ‖ ~v1.12.0 ‖ … ‖ ~v27.5.0 | 支持的 Docker 版本区间 | **RKE1** |
| 76 | first-login | true | 是否已有用户登录过（首登录引导） | `pkg/auth/api/user` |
| 77 | global-registry-enabled | false | 是否启用全局私有仓库 | |
| 78 | github-proxy-api-url | https://api.github.com | GitHub API 代理地址 | 无服务端消费方（非测试代码无引用） |
| 79 | helm-version | dev | Helm 版本 | |
| 80 | helm-max-history | 10 | Helm 发布历史保留数 | |
| 81 | ingress-ip-domain | sslip.io | 未配 server-url 时推导访问域名的后缀 | |
| 82 | install-uuid | "" | 安装唯一 ID | |
| 83 | internal-server-url | "" | 集群内访问 server 的地址 | |
| 84 | internal-cacerts | "" | internal-server-url 对应的 CA | |
| 85 | is-rke | "" | 标记是否 RKE（`pkg/controllers/managementagent/endpoints`） | **RKE1** |
| 86 | jailer-timeout | 60 | 节点上 jailed 命令超时（`pkg/jailer`） | **RKE1**（自定义节点命令执行） |
| 87 | k8s-version | "" | Kubernetes 版本 | |
| 88 | k8s-version-to-service-options | "" | K8s 版本 → RKE service options 映射（`pkg/kontainerdrivermetadata`） | **RKE1** |
| 89 | k8s-version-to-images | "" | K8s 版本 → RKE 系统镜像映射 | **RKE1** |
| 90 | k8s-versions-current | "" | 当前推荐版本列表 | |
| 91 | k8s-versions-deprecated | "" | 已弃用版本列表 | |
| 92 | kdm-branch | release-v2.11 | KDM 分支 | |
| 93 | machine-version | dev | rancher/machine 版本 | |
| 94 | namespace | $CATTLE_NAMESPACE | Rancher 所在命名空间 | **ENV** |
| 95 | password-min-length | 12 | 密码最小长度 | |
| 96 | peer-service | $CATTLE_PEER_SERVICE | HA 对端 service（`pkg/metrics`、`pkg/tunnelserver`） | **ENV** |
| 97 | rke-version | "" | RKE 版本 | **RKE1** |
| 98 | rke-metadata-config | {"url":"https://releases.rancher.com/kontainer-driver-metadata/release-v2.11/data.json","refresh-interval-minutes":"1440"} | KDM 元数据源（`:517-529`） | **RKE1** |
| 99 | server-image | rancher/rancher | server 镜像 | |
| 100 | server-url | "" | Rancher 对外 URL | |
| 101 | server-version | dev | server 版本 | |
| 102 | system-agent-version | "" | system-agent 版本 | |
| 103 | wins-agent-version | "" | Windows wins agent 版本 | |
| 104 | csi-proxy-agent-version | "" | csi-proxy 版本 | |
| 105 | csi-proxy-agent-url | https://acs-mirror.azureedge.net/csi-proxy/%[1]s/…tar.gz | csi-proxy 下载地址 | |
| 106 | system-agent-install-script | https://github.com/rancher/system-agent/releases/download/v0.3.12/install.sh | system-agent 安装脚本 | |
| 107 | wins-agent-install-script | https://raw.githubusercontent.com/rancher/wins/v0.5.0/install.ps1 | wins 安装脚本 | |
| 108 | system-agent-installer-image | "" | 镜像（注释仅说明由环境变量定义） | **ENV**（注释：Defined via environment variable） |
| 109 | system-agent-upgrade-image | "" | 同上 | **ENV** |
| 110 | wins-agent-upgrade-image | "" | Windows 升级镜像 | |
| 111 | system-namespaces | kube-system,kube-public,cattle-system,cattle-alerting,cattle-logging,cattle-prometheus,ingress-nginx,cattle-global-data,cattle-istio,kube-node-lease,cert-manager,cattle-global-nt,security-scan,cattle-fleet-system,cattle-fleet-local-system,calico-system,tigera-operator,cattle-impersonation-system,rancher-operator-system,cattle-csp-adapter-system,calico-apiserver,cattle-elemental-system | 系统命名空间列表（`:33-56`） | 含 csp-adapter、elemental 等 Rancher 专有 ns |
| 112 | system-upgrade-controller-chart-version | "" | system-upgrade-controller chart 版本 | |
| 113 | tls-min-version | 1.2 | server TLS 最低版本 | |
| 114 | tls-ciphers | TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,…（6 个） | server TLS 密码套件 | |
| 115 | whitelist-domain | forums.rancher.com | 允许 UI 访问的域名白名单（`pkg/multiclustermanager/whitelist`） | |
| 116 | whitelist-envvars | HTTP_PROXY,HTTPS_PROXY,NO_PROXY | 透传给 agent 的环境变量白名单（`:587-597`） | |
| 117 | auth-user-info-resync-cron | 0 0 * * * | 用户组信息定时同步 cron | |
| 118 | api-ui-version | 1.1.11 | API UI（swagger 风格）版本 | |
| 119 | rotate-certs-if-expiring-in-days | 7 | Rancher **自身** CA 证书临期轮换阈值（`pkg/tls/tls.go:235`） | 非 RKE1（已核实是 server 证书） |
| 120 | cluster-template-enforcement | false | 强制使用集群模板（`pkg/api/norman/customization/cluster/validator.go:107`） | |
| 121 | initial-docker-root-dir | /var/lib/docker | Docker 根目录 | **RKE1** |
| 122 | system-catalog | external | 系统 chart 来源：external / bundled（`pkg/catalogv2`） | |
| 123 | chart-default-branch | release-v2.11 | 系统 chart 仓库分支 | |
| 124 | system-managed-charts-operation-timeout | 300s | 系统_chart 操作超时 | |
| 125 | fleet-default-workspace-name | fleetconst.ClustersDefaultNamespace | 未指定 workspace 的集群默认 Fleet workspace | |
| 126 | shell-image | buildconfig.DefaultShellVersion | rancher-shell 镜像 | |
| 127 | ignore-node-name | "" | 同步 v1.node → v3.node 时忽略的节点（`pkg/node`） | **MCM**（注释明确写 v3.node） |
| 128 | no-default-admin | "" | 不创建默认 admin | |
| 129 | aks-refresh | 300 | AKS 上游刷新间隔（秒） | |
| 130 | eks-refresh-cron | */5 * * * * | 已弃用，被 eks-refresh 取代 | |
| 131 | eks-refresh | 300 | EKS 刷新间隔 | |
| 132 | gke-refresh | 300 | GKE 刷新间隔 | |
| 133 | hide-local-cluster | false | UI 是否隐藏 local 集群 | 无服务端消费方 |
| 134 | machine-provision-image | rancher/machine:v0.15.0-rancher125 | machine-provision Job 镜像 | |
| 135 | system-feature-chart-refresh-seconds | 21600 | 系统 feature chart 刷新间隔 | |
| 136 | cluster-agent-default-affinity | 大段 JSON（`agent_customization.go:6-103`） | cluster agent 默认 affinity | |
| 137 | fleet-agent-default-affinity | JSON（`agent_customization.go:106-125`） | fleet agent 默认 affinity | |
| 138 | max-ui-plugin-file-byte-size | 31457280（30MB） | UI 插件最大文件大小 | **UI 扩展/插件** |
| 140 | cluster-agent-default-priority-class | {"preemptionPolicy":"PreemptLowerPriority","value":1000000000} | cluster agent PriorityClass | |
| 141 | cluster-agent-default-pod-disruption-budget | {"minAvailable":"1","maxUnavailable":"0"} | cluster agent PDB | |
| 143 | rke2-default-version | "" | RKE2 默认版本 | |
| 144 | k3s-default-version | "" | K3s 默认版本 | |
| 147 | auth-token-max-ttl-minutes | 129600（90 天） | token 最大 TTL（UI 会话除外） | |
| 150 | auth-user-info-max-age-seconds | 3600 | 触发组同步的 token 最大年龄 | |
| 153 | auth-user-session-ttl-minutes | 960（16 小时） | 登录会话 token TTL | |
| 159 | auth-user-session-idle-ttl-minutes | 960 | 会话空闲 TTL（必须 ≤ 上一项） | |
| 163 | chart-default-url | https://git.rancher.io/ | 系统 chart 仓库 URL（仅测试用） | |
| 168 | disable-inactive-user-after | "" | 不活跃用户多久后禁用（空=关闭） | |
| 174 | delete-inactive-user-after | "" | 不活跃用户多久后删除（空=关闭） | |
| 178 | user-retention-dry-run | false | 用户保留流程 dry-run | |
| 183 | user-last-login-default | "" | 无 LastLogin 时使用的默认时间 | |
| 187 | user-retention-cron | "" | 用户保留流程 cron | |
| 191 | config-map-name | rancher-config | 旧配置 configmap 名 | 注释：Deprecated, 2.8.0 移除 |
| 195 | csp-adapter-min-version | "" | CSP adapter 最低版本（`pkg/controllers/dashboard/cspadaptercharts`） | **CSP adapter** |
| 199 | fleet-min-version | "" | Fleet chart 最低版本 | 已弃用，被 fleet-version 取代 |
| 202 | fleet-version | "" | Fleet chart 精确版本 | |
| 205 | aks-operator-version | "" | aks-operator chart 版本 | |
| 208 | eks-operator-version | "" | eks-operator chart 版本 | |
| 211 | gke-operator-version | "" | gke-operator chart 版本 | |
| 215 | kubeconfig-default-token-ttl-minutes | 43200（30 天） | 用户 kubeconfig 的 token TTL | |
| 219 | kubeconfig-generate-token | true | kubeconfig 是否内嵌 token（否则内嵌 login 命令） | |
| 222 | partner-chart-default-branch | main | partner chart 分支 | |
| 226 | partner-chart-default-url | https://git.rancher.io/ | partner chart URL | |
| 229 | rancher-webhook-version | "" | rancher-webhook 版本 | |
| 232 | remodialer-proxy-version | "" | remote-dialer-proxy 版本 | 键名本身拼写错误（remodialer） |
| 235 | rancher-provisioning-capi-version | "" | CAPI controller chart 版本 | |
| 238 | rke2-chart-default-branch | main | RKE2 chart 分支 | |
| 242 | rke2-chart-default-url | https://git.rancher.io/ | RKE2 chart URL | |
| 246 | s3-bucket-check-timeout | 30s | etcd 备份 S3 桶存在性检查超时（`pkg/api/norman/store/cluster/cluster_store.go:1443`） | **候选 RKE1**（norman cluster store 的 etcd 备份） |
| 250 | system-default-registry | $CATTLE_BASE_REGISTRY | 全局私有仓库前缀（`PrefixPrivateRegistry` :377-383） | **ENV** |
| 254 | k3s-based-upgrader-uninstall-concurrency | 5 | 卸载旧版 k3s-based-upgrade app 的并发数 | 旧 K3s 升级 app 残留 |
| 257 | ui-banners | {} | 页头/页脚自定义横幅 | |
| 261 | ui-brand | $CATTLE_BASE_UI_BRAND | 品牌值（如 suse，用于 Prime） | **ENV** |
| 265 | ui-community-links | true | UI 显示社区链接 | 已弃用，被 ui-custom-links 取代 |
| 268 | ui-custom-links | "" | 自定义链接（首页/支持页） | |
| 271 | ui-dashboard-path | /usr/share/rancher/ui-dashboard | dashboard 静态文件路径 | |
| 274 | ui-dashboard-index | https://releases.rancher.com/dashboard/release-2.11/index.html | 远程 dashboard index | |
| 277 | ui-dashboard-harvester-legacy-plugin | https://releases.rancher.com/harvester-ui/plugin/harvester-1.0.3-head/…umd.min.js | Harvester 集群缺少自带插件时使用的插件 | **Harvester + UI 插件** |
| 280 | ui-default-landing | vue | 登录后默认落地页 | |
| 283 | ui-favicon | "" | 自定义 favicon | |
| 286 | ui-feedback-form | "" | 反馈表单 | Ember UI 专用（注释） |
| 289 | ui-index | https://releases.rancher.com/ui/release-2.11/index.html | 旧 Ember UI index | |
| 293 | ui-issues | "" | “提 Issue”跳转地址 | 已弃用 |
| 296 | ui-k8s-default-version-range | <=1.14.x | UI 默认 K8s 版本范围 | Ember UI 专用（注释） |
| 299 | ui-k8s-supported-versions-range | >= 1.11.0 <=1.14.x | UI 支持的 K8s 版本范围 | Ember UI 专用（注释） |
| 303 | ui-offline-preferred | dynamic | UI 资源本地/远程（true/false/dynamic） | |
| 306 | ui-path | /usr/share/rancher/ui | Ember UI 路径 | |
| 309 | ui-performance | "" | 大资源量下的实验性 UI 性能设置 | |
| 312 | ui-pl | rancher | 厂商名 | |
| 315 | ui-primary-color | "" | UI 主色 | |
| 318 | ui-link-color | "" | 链接色 | |
| 321 | ui-login-background-light | "" | 登录页浅色背景 | |
| 322 | ui-login-background-dark | "" | 登录页深色背景 | |
| 325 | ui-banner-light | "" | 首页浅色横幅背景 | |
| 326 | ui-banner-dark | "" | 首页深色横幅背景 | |
| 329 | ui-extensions | "" | 配置 UI Extensions | **UI 扩展/插件** |
| 332 | ui-banner-header | "" | 页头横幅 | |
| 333 | ui-banner-footer | "" | 页脚横幅 | |
| 334 | ui-banner-login-consent | "" | 登录同意横幅 | |
| 337 | ui-preferred | vue | 默认 UI 为 dashboard | |
| 341 | skip-hosted-cluster-chart-installation | $CATTLE_SKIP_HOSTED_CLUSTER_CHART_INSTALLATION | 跳过安装 hosted cluster chart（仅开发用） | **ENV** |
| 342 | machine-provision-image-pull-policy | Always | machine-provision 镜像拉取策略（`:601-614`） | |
| 347 | eula-agreed | "" | 仅 UI 使用，服务端只注册以防被清理（`:344-346`） | UI 专用 |
| 348 | display-add-extension-repos-banner | "" | 同上 | UI 专用 + **UI 扩展** |
| 349 | ui-logo-light | "" | 同上 | UI 专用 |
| 350 | ui-logo-dark | "" | 同上 | UI 专用 |
| 351 | ui-theme | "" | 同上 | UI 专用 |
| 352 | cli-version | "" | 同上 | UI 专用 |
| 353 | has-support | "" | 同上 | UI 专用 |
| 354 | auth-password-requirements-description | "" | 同上 | UI 专用 |
| 355 | api-host | "" | 同上 | UI 专用 |
| 359 | unprivileged-jail-user | true | jailed 命令是否用非 root 用户执行（`pkg/jailer`、`pkg/controllers/management/node`） | **RKE1** |
| 368 | imported-cluster-version-management | true | 导入的 RKE2/K3s 集群启用版本管理 | |

**计数：156 个设置键**（`grep -c 'NewSetting("' pkg/settings/setting.go` = 156；函数定义 `func NewSetting(name, def string)` 后无引号，不计入）。全仓库其他 `NewSetting(` 命中仅为 k8s 生成代码的构造函数（`pkg/generated/norman/.../zz_generated_setting_controller.go:48`、`pkg/apis/.../zz_generated_list_types.go:853`），不是设置键。

### A.1 备注（Kcloude 明确不实现的部分）

| 类别 | 涉及设置键 | 依据 |
|---|---|---|
| **RKE1** | engine-install-url, engine-iso-url, engine-newest-version, engine-supported-range, is-rke, rke-version, rke-metadata-config, k8s-version-to-service-options, k8s-version-to-images, initial-docker-root-dir, jailer-timeout, unprivileged-jail-user | 键名 `engine-*`/`rke-*`、默认值为 docker/rancheros、消费方为 `pkg/jailer`、`pkg/controllers/managementagent/endpoints`、`pkg/kontainerdrivermetadata` |
| **候选 RKE1**（未完全确认） | s3-bucket-check-timeout（etcd 备份 S3 检查，norman cluster store）, k3s-based-upgrader-uninstall-concurrency（旧 k3s 升级 app） | 仅凭注释与消费包判断 |
| **Harvester** | ui-dashboard-harvester-legacy-plugin | 注释原文 “Harvester Cluster … Harvester plugin” |
| **UI 扩展/插件** | max-ui-plugin-file-byte-size, ui-extensions, display-add-extension-repos-banner | 注释原文 “ui plugins” / “UI Extensions” |
| **CSP adapter** | csp-adapter-min-version；system-namespaces 中的 `cattle-csp-adapter-system` | 注释原文 “CSP adapter” |
| **MCM 遗留** | ignore-node-name | 注释原文 “syncing v1.node to v3.node” |
| **Telemetry** | 无 | `pkg/` 下非生成 Go 代码中无任何 “telemetry” 引用；telemetry 只存在于 UI dashboard |
| **Rancher 自有 UI/品牌/Ember 切换**（非任务候选，但对 Kcloude 无意义） | ui-dashboard-path, ui-dashboard-index, ui-index, ui-path, ui-offline-preferred, ui-default-landing, ui-preferred, ui-feedback-form, ui-issues, ui-k8s-*-range, api-ui-version, ui-brand, ui-pl, ui-*color, ui-*background, ui-banner-*, 以及 9 个“UI 专用”键 | 注释多为 “Ember UI specific” |

---

## 附录 B Rancher v2.11.0 Feature Flag（26 个）

来源：`pkg/features/feature.go`。签名 `newFeature(name, description, def, dynamic, install)`（`feature.go:390-405`）。
- `dynamic=false` 表示改值后必须重启 Rancher（`feature.go:186-187, 353-357`）。
- `install=false` 表示 Rancher 不创建 Feature CR，由别处安装管理（`feature.go:188-189`）。
- 有效值优先级：`LockedValue > Spec.Value > Status.Default`（`feature.go:181-183, 376-387`）。
- 启动参数 `--features=a=true,b=false`（`CATTLE_FEATURES`）可覆盖默认值（`feature.go:303-339`，`main.go` 的 `features` flag）。
- `.Disable()` 在非测试代码中**无任何调用**（已 grep `pkg` 与 `cmd`），因此所有 feature 都会注册。

| 名称（Go 变量） | flag | 说明 | 默认 | dynamic | install |
|---|---|---|---|---|---|
| UnsupportedStorageDrivers | unsupported-storage-drivers | 允许使用未默认启用的存储 provider/provisioner 类型 | false | true | true |
| IstioVirtualServiceUI | istio-virtual-service-ui | 暴露 Istio VirtualService/DestinationRule 的增删改查 UI | true | true | true |
| MCM | multi-cluster-management | 多集群 provisioning 与管理 | true | false | true |
| MCMAgent | multi-cluster-management-agent | 在下游集群运行 MCM 的下游控制器 | false | false | false |
| Fleet | fleet | 启动 Rancher 时安装 Fleet | true | false | true |
| Gitops | continuous-delivery | Fleet 中的 GitOps 组件 | true | false | true |
| Auth | auth | 启用认证 | true | false | false |
| EmbeddedClusterAPI | embedded-cluster-api | 启用 Rancher 管理的 cluster-api 核心 controller | true | false | false |
| ManagedSystemUpgradeController | managed-system-upgrade-controller | 以 managed system chart 方式安装 system-upgrade-controller | true | false | false |
| RKE2 | rke2 | 启用 RKE2 provisioning | true | false | true |
| Legacy | legacy | 启用 legacy 功能 | false | true | true |
| ProvisioningV2 | provisioningv2 | 启用基于 cluster-api 的 provisioning 框架 | true | false | false |
| TokenHashing | token-hashing | token 单向哈希（一旦开启不可关闭） | false | true | true |
| Harvester | harvester | 启用 Harvester 集成（导入/管理 Harvester 集群） | true | true | true |
| RKE1CustomNodeCleanup | rke1-custom-node-cleanup | 删除 RKE1 自定义集群时清理节点 | true | true | true |
| HarvesterBaremetalContainerWorkload | harvester-baremetal-container-workload | [Experimental] 向底层 Harvester 集群部署容器工作负载 | false | true | true |
| ProvisioningV2FleetWorkspaceBackPopulation | provisioningv2-fleet-workspace-back-population | [Experimental] 允许修改 provisioning v2 集群的 Fleet workspace 名 | false | false | true |
| UIExtension | uiextension | 启动时启用 UI Extensions | true | false | true |
| UISQLCache | ui-sql-cache | [Experimental] SQLite 缓存以提升 UI 性能 | false | false | true |
| RKE1UI | rke1-ui | UI 中启用 RKE1 provisioning | true | true | true |
| ProvisioningPreBootstrap | provisioningprebootstrap | 支持在下游集群运行 pre-bootstrap 工作负载 | false | false | true |
| CleanStaleSecrets | clean-stale-secrets | 清理 cattle-impersonation 命名空间中未使用的 impersonation secret | true | false | true |
| AggregatedRoleTemplates | aggregatedroletemplates | [Experimental] RoleTemplate 生成的 RBAC 使用 aggregation（安装后锁定） | false | false | true |
| ClusterAgentSchedulingCustomization | cluster-agent-scheduling-customization | 部署 cattle-cluster-agent 时自动创建 PDB 与 PriorityClass | false | true | true |
| ImperativeApiExtension | imperative-api-extension | 以 k8s aggregation layer 启用 imperative API 扩展 | true | false | true |
| Provisioningv2ETCDSnapshotBackPopulation | v2prov-etcd-snapshot-backpopulate | 为下游集群在 local 集群创建 ETCD Snapshot CR | true | false | true |

**计数：26 个 feature。**

Kcloude 明确不实现的 feature：`rke1-ui`、`rke1-custom-node-cleanup`（RKE1）；`harvester`、`harvester-baremetal-container-workload`（Harvester）；`uiextension`（UI 扩展）。`legacy` 默认 false 且 `MigrateFeatures`（`pkg/features/migrate.go:41-50`）在无记录时把它创建为 true。`istio-virtual-service-ui` 是 Istio，非上述候选类别，未标注。

---

---

## 附录 C 资源 / 应用复核报告（2026-12-26）

> 路径缩写见报告开头。报告里引用的「项目差距文档第 389 行」是修订前的旧行号，对应现在处置表第 3 行。

# Kcloude 功能声明静态核验（verify-v2）

核验方式：只读。Rancher 参考为 /Users/atap/Code/project/web/rancher（v2.11.0）。未运行构建、测试或任何集群命令，结论全部来自源码阅读。

路径缩写（根目录 /Users/atap/Code/project/web/kcloude/）：

| 缩写 | 目录 |
|---|---|
| WL | services/workload/cmd/server |
| NW | services/network/cmd/server |
| ST | services/storage/cmd/server |
| CF | services/config/cmd/server |
| FL | services/fleet/cmd/server |
| AG | services/agent/cmd/agent |
| CL | services/cluster/cmd/server |
| CM | kcloude-common |
| GW | services/gateway/cmd/server |
| AU | services/auth/cmd/server |
| WEB | apps/web/src |
| RN | /Users/atap/Code/project/web/rancher |

### C.1 逐项结论

统计：15 项中 CONFIRMED 9，PARTIAL 6，OVERCLAIMED 0。F6 的两个机制都存在，但其本地评估循环与 Rancher 语义有明显偏差，见该行和 (b) 第 2 条。

| 编号 | 结论 | 证据 (file:line) | 缺口或偏差 |
|---|---|---|---|
| E1 | PARTIAL | 动作注册 WL main.go:146-262；Deployment 增改 WL k8s.go:290-385；scale :418-434；restart :436-454；rollback :456-514；image :516-534；logs :536-572。结构化字段 WL pod_spec.go:17-221（command/args/env/envFrom/ports/resources/volumeMounts/三类 Probe/securityContext/initContainers/serviceAccountName/nodeSelector/tolerations/affinity/podSecurityContext/imagePullSecrets/volumes/priorityClassName），WL controller_spec.go:14-214（strategy/maxSurge/maxUnavailable/minReadySeconds/revisionHistoryLimit/progressDeadlineSeconds，STS updateStrategy/updatePartition/podManagementPolicy/volumeClaimTemplates，CronJob concurrencyPolicy/timeZone/suspend 等） | ① 主容器只有一个：所有路径都写 `Containers[0]`（k8s.go:308,371,529,865,1047,1132,1306），`containers` 键不存在，表单无法加 sidecar（只能加 initContainers 或走 YAML）。② 没有"暂停 Deployment"：动作表只有 scale/restart/rollback/image/logs（main.go:158-173），全仓库无 `spec.paused`；前端也没有暂停按钮（WEB workloads.jsx:304）。③ 回滚不能指定 revision：`rollbackAction` 对 Deployment 直接调 `kubectlRollbackDeployment`，不读 `Body["revision"]`（main.go:108-114）；实现是列出属于该 Deployment 的 ReplicaSet，取"小于当前 revision 的最大值"，把它的 `Spec.Template` 拷回 Deployment 后 Update（k8s.go:466-513），等价于 `kubectl rollout undo`（不带 --to-revision），由控制器生成新 revision。前端"回滚版本"也不传 revision（workloads.jsx:304-306）。④ rollback/image/logs 只有 Deployment 有。各资源动作见下表。 |
| E2 | CONFIRMED | 日志 WL k8s.go:578-619（container、tailLines 1~2000 默认 200、timestamps、previous、sinceSeconds）、:640-665；events :667-705；删除 :623-638；一次性 ticket WL terminal.go:62（60s 过期）、:68-79（取出即删除）、:194-214；WebSocket `/v1/pod-terminal` main.go:291，exec `/bin/sh` 带 TTY，终端 ticket 动作 main.go:196 | 命名有误导：`terminal` 动作（k8s.go:707-759）不是终端，只是一次性的只读 `id; hostname`，真正终端走 `terminalTicket`。ticket 存在进程内存（terminal.go:38-43），重启即丢、多副本不共享。Shell 固定 `/bin/sh`，不可选。Deployment 级日志只取第一个 Pod、固定 200 行（k8s.go:562-567）。 |
| E3 | PARTIAL | 多文档 apply：WL k8s.go:1457-1617（`YAMLOrJSONDecoder` 循环解码 :1481-1549，SSA `ApplyPatchType`+Force :1592-1594）。dry-run 与 diff 不在 workload 服务，而在 kcloude-cluster 通用资源接口：CL generic_resources.go:572-586（`dryRun` 字段）、:647-665、:786-790（`metav1.DryRunAll`）；diff :693-741，比较函数 :161-199。前端 WEB k8s_resources.jsx:139,284 | ① workload 的 `/api/workload/yaml` 请求体只有 yaml 和 cluster（k8s.go:1459-1462），没有 dry-run 也没有 diff；工作负载页"YAML 导入"直接调用它（workloads.jsx:169），是立即生效的 apply。② diff 是朴素的递归 JSON 比较：数组整体比较（顺序敏感），没有经过服务端合并或默认值，不等于 Rancher 的 server-side dry-run 效果。③ 多文档非原子：中途失败时前面的已生效，接口会如实报告"已应用 N 个"（k8s.go:1596-1614）。④ FieldManager 拼写为 `kcloudde-yaml`（k8s.go:1567）。 |
| E4 | CONFIRMED | 监听列表 AG informers.go:25-48；informer 创建 :166-196（`NewSharedIndexInformer(..., 0, ...)` :178）；事件合并 :88-123；错误限频 :71-81；心跳 AG main.go:116 | 共 22 种：nodes、pods、deployments、statefulsets、daemonsets、replicasets、jobs、cronjobs、services、ingresses、networkpolicies、configmaps、secrets、persistentvolumeclaims、persistentvolumes、storageclasses、volumesnapshots、volumesnapshotclasses、horizontalpodautoscalers、poddisruptionbudgets、limitranges、resourcequotas。一句话：所有 informer 的 resync 周期都是 0（不做周期性 relist），事件进入容量 256 的通道（满则丢弃），首个事件开启 500ms 合并窗口，窗口内事件全部并入后向控制面 `/__kcloude/event` 发一次 POST，另有每 15s 心跳。注意这是固定 500ms 节流，不是后续事件会顺延的 trailing debounce。没有监听 events、namespaces、serviceaccounts 等。 |
| F1 | CONFIRMED | 请求是自由 map，无结构体。端口 NW network_spec.go:25-57（`portSpecs` 直接解码为 `[]corev1.ServicePort`，因此 name/protocol/port/targetPort/nodePort/appProtocol 都支持，nodePort 限定 30000-32767）；type/selector/clusterIP/Headless NW k8s.go:157-194、:224-237；externalTrafficPolicy/internalTrafficPolicy :60-80；sessionAffinity(+timeout) :81-103；externalIPs :104-114；loadBalancerSourceRanges :115-125；loadBalancerClass :126-133；另支持 publishNotReadyAddresses、allocateLoadBalancerNodePorts、ipFamilies、ipFamilyPolicy | 不支持 `ExternalName` 类型（k8s.go:224-237）。selector 只支持 `k=v` 字符串（仅 MatchLabels，k8s.go:86-95）。Service 自身的 metadata.labels 被直接设成 pod selector（k8s.go:183）。Headless 与非 Headless 之间不允许直接转换（k8s.go:286-299）。 |
| F2 | CONFIRMED | NW network_spec.go:185-220（`rules` 为完整 `[]networkingv1.IngressRule`、`tlsSpec` 为 `[]networkingv1.IngressTLS`、`defaultBackend`）；ingressClassName 字段名 `class` NW k8s.go:404-406，更新 :605-612；简化模式 hosts/tlsSecret k8s.go:388-443 | 无实质缺口。 |
| F3 | PARTIAL | PVC 创建 ST k8s.go:80-148：capacity、accessMode（可逗号多选，:54-77）、storageClass（:105-107）；扩容 `expandVolumeAction` :219-266（校验 StorageClass 的 allowVolumeExpansion :244-252），编辑 capacity 也可扩 :166-178；快照恢复 `restoreSnapshotAction` :644-723（新 PVC 的 DataSource 为 VolumeSnapshot :706） | PVC 创建不支持 `volumeMode`（只在快照恢复时从源 PVC 继承 :674-704）、不支持 `dataSource`（从 PVC 克隆不存在）、不支持 `selector`。"从快照恢复"只能通过快照页的 restore 动作，不能在创建 PVC 时选 dataSource。编辑接口会把 accessMode/storageClass 发给 API（:179-188），对已绑定 PVC 会被 K8s 拒绝。 |
| F4 | CONFIRMED | 创建 ST k8s.go:269-343（provisioner 必填、reclaimPolicy Retain/Delete、bindingMode、allowExpansion、parameters JSON 字符串 :345-356、isDefault）；更新 :383-475（provisioner 不可改 :398-399）；`setDefault` 动作 :493-520；注册 ST main.go:43 | "设为默认"的做法：给本类加注解 `storageclass.kubernetes.io/is-default-class=true`，并把其它类的该注解改成 `"false"`（:359-378、:512-513），不是删除注解；取消默认时才删除本类注解（:448）。对 API Server 效果等价（只有 "true" 算默认）。缺口：不支持 mountOptions、allowedTopologies；创建时先清掉其它默认类再创建，创建失败会留下"无默认类"（:317-327）。Rancher 后端 Go 代码里没有对该注解的处理（RN/pkg 无命中），此项 Kcloude 是超集。 |
| F5 | CONFIRMED | 明文接口 CF k8s.go:436-460（`values` 动作，解码 data 与 stringData），注册 CF main.go:401。权限：`values` 不在只读白名单 GW authorize.go:26-41、CM crud/actions.go:173-188，因此要求 config 模块的写权限：admin、developer，或角色名含 "config"/"配置" 且不含只读字样的自定义角色（GW authorize.go:113-150）；非管理员还会以用户身份 impersonate 访问集群，受 K8s RBAC 约束（CM k8s/kubeconfig.go:318-325）。immutable：`secretImmutableGuard` CF k8s.go:277-296（已 immutable 时禁止携带 data/stringData，且不能改回 false），创建/更新写入 immutable :500-505、:567-572 | 没有独立的"查看 Secret 明文"权限，写权限与读明文绑在一起，粒度比 Rancher 的 K8s RBAC（能 get secrets 即可看）粗；角色权限靠角色名约定判断。管理员不走 impersonation（kubeconfig.go:320-321），用平台凭据读取。`yaml` 只读动作已屏蔽 data（CM crud/yaml.go:230-233）。 |
| F6 | CONFIRMED（两个机制都存在） | (a) 原生 HPA：`applyNativeHPA` CF k8s.go:649-735（autoscaling/v2，scaleTargetRef、min/max、CPU/内存 utilization 指标），由 `hpaBeforeUpdate` :640 和 BeforeCreate main.go:414-416 调用；删除时删集群对象 :785-800。(b) 本地循环：`evaluateHPA` CF main.go:155-271，`evaluateAllHPAs` :274-332，`hpaAutoEvaluateLoop` :334-355，启动 :364 | 本地循环的精确行为：服务启动时无条件开启（main.go:364），默认每 30s 一轮（`HPA_EVAL_INTERVAL` 可调，最小 1s），遍历 `config_hpas` 表中带 `metrics` 数组的全部记录。指标来源是 metrics.k8s.io 的 Pod 用量相对 Deployment 模板 requests 的平均占用率（CF k8s.go:49-155），只有 CPU 和内存，"IO读取占用"无来源会被跳过。规则是阈值触发的阶梯式：任一指标超过阈值就把副本写成该指标配置的固定目标值（clamp 到 min/max），通过 `applyHPAScale` 直接 Update Deployment 的 `spec.replicas`（k8s.go:157-184），同时把数据库状态写成 Scaling/Stable。没有任何关闭开关。偏差见 (b) 第 2 条。原生 HPA 只生成 Resource 指标，不支持 custom/external/pods/object 指标和 behavior（tolerance、stabilizationWindow）。若只配了 IO 指标，会创建一个没有 metrics 的 HPA（k8s.go:676-712）。 |
| G1 | PARTIAL（仅全局） | 表 `workload_catalog_repos` WL catalog_repos.go:20-27，`IdentityFields: ["name"]`，未设置 `ClusterScoped`；该文件与 catalog_sources.go 中没有 cluster 字段；前端 helm_catalog.jsx 无 cluster 引用 | 只有全局仓库，没有 Rancher v2.11 的集群级 `catalog.cattle.io/v1 Repo`。支持类型：HTTP Helm、OCI、Git（catalog_repos.go:122-149，前端 helm_catalog.jsx）。 |
| G2 | PARTIAL | 队列 WL helm_operations.go:24-31（容量 256、2 worker、单次 4 分钟超时）、:166-195、:369-430；操作落库 `workload_helm_operations`，重启后 Pending 重排、Running 置 Failed :226-237；impersonation :288-292 → CM k8s/kubeconfig.go:318-325；安装 WL helm.go:140-179，升级 :185-231，回滚 :250-284，卸载 :299-322 | Kcloude 支持的 Helm 选项见下方"Kcloude 支持的选项"；与 Rancher 的差距见"Rancher 有而 Kcloude 缺的 Helm 选项"。绝大多数选项被写死，用户只能传 values、chart 来源、description 和回滚的 revision。管理员执行时不 impersonate（kubeconfig.go:320-321）。 |
| G3 | CONFIRMED | CL main.go:1306-1361：遍历集群全部 Secret，解码 `helm.sh/release.v1`，每个 release 取最高版本，同步进 `workload_helm_apps`；筛选 namespace/cluster/status WL main.go:270 | 列的是集群里全部 Helm release，不限于 Kcloude 安装的。外部安装的 release `repo` 显示 "-"。按 namespace 的视图就是 namespace 筛选和列；没有按 Project 的视图（helm_apps.jsx 中无 project）。 |
| G4 | PARTIAL | 路由 FL fleet_handlers.go:671-694：workspaces（增删查）、git-repos（增删改查 + sync/pause/resume）、bundles（查）、bundle-deployments（查 + correct-drift）、clusters（查/注册/删除）、cluster-groups（增删改查）；Fleet 组件安装/状态/卸载 FL fleet_management.go:120-153。Workspace 即带 `kcloude.io/fleet-workspace=true` 标签的 Namespace（fleet_resources.go:26,575-605），`fleet-local` 保留 | (a) 可以：`POST /api/fleet/clusters` → `registerFleetCluster` fleet_resources.go:631-710，读取目标集群 kubeconfig 存为 workspace 内的 Secret，再创建 `fleet.cattle.io/v1alpha1 Cluster`（kubeConfigSecret）；前端"注册现有集群"从已导入集群中选择（WEB fleet.jsx:744,765）。(b) 可以：target 支持 clusterName、clusterGroup、clusterSelector、clusterGroupSelector，且必须指定其一（fleet_resources.go:61-75）。(c) 部分暴露：GitRepo 的 `correctDriftEnabled` 只映射为 `spec.correctDrift.enabled`（:502-506），或原样透传 `correctDrift` 对象；BundleDeployment 的 correct-drift 动作只是切换这个开关（:349-377），不是"立即纠正漂移"。(d) 有：AU fleet_workspace_rbac.go:32-53 从 GlobalRole 的 inheritedFleetWorkspacePermissions 取规则，:116-200 在每个 workspace namespace 内创建 Role 和 RoleBinding（fleet-local 除外），创建 workspace 后触发同步（fleet_handlers.go:189-202）；执行靠 impersonation 后的 K8s RBAC，Forbidden 返回 403（fleet_handlers.go:53-64,108-112）。(e) 有：把集群注册进某个 workspace 即完成分配，管理集群的本地目标由 bootstrap 自动注册且不能改绑（:637-641）。 |
| U1 | CONFIRMED（无缺失 API 函数） | 各页 tab 与按钮见下表；所有从 `../api/client` 导入的函数都在 WEB api/client.js 中有定义（workloads.jsx:19、k8s_resources.jsx:5、helm_apps.jsx:16-22、helm_catalog.jsx:5、fleet.jsx:27、config.jsx:5，以及 components/ui.jsx:4） | 工作负载页没有"暂停"按钮，与后端一致；"回滚版本"不选 revision。 |

#### E1 各资源动作一览

| 资源 | 创建/编辑 | scale | restart | rollback | 改镜像 | logs | 其它 |
|---|---|---|---|---|---|---|---|
| Deployment | 有（k8s.go:290-385） | 有 | 有（restartedAt 注解） | 有，仅回退到上一版本 | 有 | 有（取第一个 Pod） | 无 pause |
| StatefulSet | 有（k8s.go:777 起） | 有（:932） | 有（:966） | 无 | 无（编辑可改） | 无 | — |
| DaemonSet | 有 | 无 | 有（:1079） | 无 | 无 | 无 | — |
| Job | 有（更新 :1156） | — | 无（有 rerun :1204） | 无 | 无 | 有（:1179） | rerun |
| CronJob | 有 | — | 无 | 无 | 无 | 无 | trigger（:1345）、toggle 挂起/恢复（:1385-1396） |
| Pod | 禁止直接创建和编辑（main.go:184-190） | — | "restart" 即删除 Pod（k8s.go:761-773） | — | — | 有 | events、terminal、terminalTicket |

#### G2 Kcloude 支持的 Helm 选项（精确清单）

| 操作 | 用户可传 | 写死 |
|---|---|---|
| install（WL helm.go:159-167） | release 名、namespace、values、chart 来源（repo/chart/version、chartUrl、chartName、Git）、description（默认 "Installed by Kcloude"） | Wait=true、WaitForJobs=false、Timeout=3m、CreateNamespace=false |
| upgrade（helm.go:211-217） | values、chart 来源、description | Wait=true、Timeout=3m、ReuseValues = 请求未带 values |
| rollback（helm.go:261-265；revision 必填 helm_operations.go:735-739） | revision | Wait=true、Timeout=3m |
| uninstall（helm.go:310-314） | 无 | Wait=true、Timeout=3m、IgnoreNotFound=true |

#### G2 Rancher 有而 Kcloude 缺的 Helm 选项

Rancher 依据：RN pkg/api/steve/catalog/types/rest.go:28-48（ChartInstall、ChartInstallAction）、:59-67（ChartUninstallAction）、:70-95（ChartUpgradeAction、ChartUpgrade）；RN pkg/catalogv2/helmop/operation.go:444-447（MaxHistory 默认 5、Install=true）、:792-819（多 chart、generateName、labels）、:845-899（操作 Pod 与 impersonation）、:718-732（kustomize）。

| Rancher 选项 | Kcloude |
|---|---|
| timeout（用户可设） | 固定 3 分钟，不可设 |
| wait（可开关） | 固定 true，不可关 |
| noHooks（跳过 hooks） | 缺 |
| disableOpenAPIValidation | 缺 |
| force（upgrade） | 缺 |
| takeOwnership | 缺 |
| historyMax（默认 5） | 缺，走 SDK 默认值 |
| cleanupOnFail | 缺 |
| resetValues | 缺；ReuseValues 是自动推导的，不可显式指定 |
| upgrade 自动带 install=true（不存在则安装） | 缺，upgrade 只对已存在的 release |
| projectId 与自动建 namespace（含 project 注解） | 缺，CreateNamespace 固定 false |
| operationTolerations、automaticCPTolerations | 缺（Kcloude 在服务进程内执行，没有操作 Pod） |
| charts[] 一次装多个 chart（CRD chart + 主 chart） | 缺，一次一个 |
| generateName（自动生成 release 名） | 缺 |
| annotations（注入 Chart.yaml）、labels | 缺 |
| uninstall 的 dryRun / keepHistory / noHooks / description | 缺 |
| kustomize post-renderer（迁移应用） | 缺 |
| 操作 Pod 日志实时流（helm-cmd） | 以数据库里的 logs 数组代替，不是等价实现 |
| 回滚 | 反向差异：Kcloude 有独立的 rollback 操作，Rancher 没有单独的 rollback，走 upgrade 指定版本 |

atomic 与 dependency update 两边都没有暴露，不计入缺口。

#### U1 各页 tab 与主要动作

| 页面 | tab / 主要动作 |
|---|---|
| workloads.jsx | Deployment、Pod、StatefulSet、DaemonSet、Job、CronJob；创建负载、YAML 导入、扩缩容、编辑镜像、查看日志、重启、回滚版本、查看 YAML、编辑配置、删除；Pod 的交互终端、容器信息、日志、查看事件、重启 Pod、删除；Job 的创建任务、日志；CronJob 的立即执行（:301-306,491-493） |
| k8s_resources.jsx | 编辑、事件、删除、刷新、Dry-run / Diff、Apply（:139,284） |
| helm_apps.jsx | 应用列表与操作列表两个视图；安装 Helm 应用、刷新、日志、重试、回滚到此版本、卸载、刷新操作 |
| helm_catalog.jsx | 仓库表与 Chart 表；添加仓库（HTTP Helm / OCI Registry / Git Catalog）、刷新列表、Charts、刷新、编辑、删除、查看 |
| fleet.jsx | Workspace 新建/删除当前；tab：GitRepo、Bundle、BundleDeployment、集群与分组；GitRepo 的同步、暂停/恢复、漂移纠正开关、删除；注册现有集群、创建 ClusterGroup、从 Workspace 移除集群；Fleet 组件安装/状态/卸载（:229,546-551,701-749） |
| config.jsx | ConfigMap、Secret、HPA；创建、立即评估、创建 HPA、添加指标、删除（:377-430） |

### C.2 假成功 / 风险发现

1. **HPA 本地评估循环与原生 HPA 抢写副本数**（CF main.go:334-364，k8s.go:157-184）。同一条记录既创建原生 HPA，又被本地循环每 30s 直接改 Deployment 的 `spec.replicas`，两个控制面会互相覆盖。本地循环只会按阈值调到固定副本数，没有缩容逻辑：指标回落后保持当前副本（main.go:247-270），不会回到 min。只支持 Deployment 目标。服务启动即开启，没有关闭开关。项目自己的差距文档也计划删除它（/Users/atap/Code/project/web/kcloude/docs/RANCHER_FEATURE_GAP_ANALYSIS.md:389），但代码仍在。这是与 Rancher 语义最明显的偏差。
2. **Fleet "correct-drift" 不是纠正漂移**（FL fleet_resources.go:349-377）。它只切换 `spec.correctDrift.enabled`。当 BundleDeployment 带有 repo-name 标签时，改的是父 GitRepo，等于一次性改变了该 GitRepo 在所有集群上所有部署的漂移策略。Fleet 真正的"立即重新部署"是递增 BundleDeployment 上的 `fleet.cattle.io/force-sync-generation` 注解，这里没有做（GitRepo 的 sync 有递增 forceSyncGeneration，:333-347）。前端文案"已启用/关闭自动纠正漂移"（fleet.jsx:406）是准确的，但路由名容易误解。
3. **Deployment 回滚接受但不使用 `revision` 参数**（WL main.go:108-114）。API 收下这个参数后总是回退到上一版本。
4. **"重启 Pod" 对独立 Pod 是永久删除**（WL k8s.go:761-773）。实现是删除 Pod 并删除数据库行，只有受控制器管理的 Pod 才会重建。
5. **只写数据库的 scale/restart/rollback 分支**（WL main.go:71-78、:89-104、:115-124）。非 Deployment 资源走这些分支时只改状态字段并返回成功。目前只有 deployments 注册了这三个动作（main.go:158-173），所以不可达，属于潜伏的假成功路径。
6. **`terminal` 动作名不副实**（WL k8s.go:707-759）。它只执行一次只读的 `id; hostname`，并且在只读白名单里（CM crud/actions.go:178，GW authorize.go:30）。
7. **Secret 明文的权限门较粗**（GW authorize.go:113-150）。读明文用的是"config 模块写权限"，靠角色名约定判断，没有单独的查看权限。
8. **StorageClass 设默认不是原子操作**（ST k8s.go:317-327）。先撤销其它默认类再创建新类，创建失败后集群可能没有任何默认类。
9. **只配 IO 指标会创建没有 metrics 的 HPA**（CF k8s.go:676-712）。
10. **同一集群可能被注册到多个 Fleet workspace**（FL fleet_resources.go:631-710）。`registerFleetCluster` 只校验非管理集群、workspace 存在且带标签、本 workspace 内重名，没有跨 workspace 去重。仅从代码阅读得出，未实测。

未发现接口返回成功却完全不做事的情况：workload、network、storage、config 的增删改和动作都调用了真实的 Kubernetes API，Helm 操作在 SDK 执行成功后才标记 Succeeded。

### C.3 未能确定

- `RedactKubernetesObject`（CM k8s/resource.go:43 起）是否剔除 `status` 等只读字段。如果没有，通用 diff 会把 live 对象独有的字段都报成"removed"。
- Rancher Dashboard 一侧是否处理默认 StorageClass 注解。只确认了 RN/pkg 的 Go 代码里没有命中。
- `helmBeforeDelete`（WL main.go:275）的实现未读，未确认直接删除记录时是否卸载 release。
- Kcloude 是否内置与 Rancher 对应的 Fleet workspace 角色模板（fleet-workspace-admin、fleet-workspace-readonly 等）。只读了同步机制（AU fleet_workspace_rbac.go），未读角色种子数据。
- 从集群同步进 `config_hpas` 的原生 HPA 记录是否带 `metrics[].target > 0`。如果带，本地循环会对非 Kcloude 创建的 HPA 也生效（CF main.go:192-194,294-297）。
- 工作负载页 CronJob 的挂起/恢复按钮是否存在（后端 toggle 动作存在，前端只确认了"立即执行"）。

---

## 附录 D 认证 / RBAC / Project / 导入集群复核（2026-12-26）


方法：只读 `/usr/bin/grep` + 定点阅读。结论：CONFIRMED / PARTIAL / OVERCLAIMED。

### D.1 认证与 Token

| 编号 | 结论 | 证据 | 缺口 |
| --- | --- | --- | --- |
| A1 用户 CRUD/启停/重置密码/管理员保护/bcrypt | CONFIRMED | `services/auth/cmd/server/main.go:209,217,221`（disable/enable/resetPassword）；`:67,93,226` bcrypt；`:211,299` 内置管理员不可禁用/删除 | — |
| A2 全部 Provider、加密、脱敏 | CONFIRMED | provider 类型串：local、github、googleoauth、activedirectory、openldap、freeipa、ping、adfs、keycloak、okta、shibboleth、oidc、keycloakoidc、genericoidc（azure 另处定义）；AES-GCM 在 `packages/common/k8s/crypto.go:17,33,37`（`enc:v1:`） | 生产真实 IdP 验收未做 |
| A3 登出失效 | CONFIRMED | JWT claim `tv`（`packages/common/auth/jwt.go:21`）；逐请求比较 `services/auth/internal/rpc/handler.go:218`；禁用/重置/改密时递增 `main.go:72,193,214,231,240` | — |
| A4 API Token | PARTIAL（逻辑不同） | sha256 哈希 `services/system/cmd/server/tokens.go:39`；过期检查 `:253-254`；网关校验 `services/gateway/cmd/server/proxy.go:28` | `scope` 是角色名列表（默认 `developer`，`admin`/`*` 为管理员，`tokens.go:122-124,259-263`），不是 Rancher 的「继承用户权限 + 可选 clusterId 范围」 |
| A5 过期 Token 清理 | OVERCLAIMED（缺失） | 全仓库无 purge/过期清理任务 | 需新增 |

### D.2 RBAC

| 编号 | 结论 | 证据 | 缺口 |
| --- | --- | --- | --- |
| B1 RoleTemplate 模型 | PARTIAL | `services/auth/internal/rbac/types.go:31-40`：name/displayName/context/rules/inheritedRoleTemplates/builtin/locked/description | 缺 administrative、hidden、labels（聚合）、projectCreatorDefault/clusterCreatorDefault |
| B3 GlobalRole/Binding | PARTIAL | `types.go:42-66`：GlobalRole 含 rules/inheritedClusterRoles/inheritedFleetWorkspacePermissions/newUserDefault；Binding 主体支持 userName 与 groupPrincipalName | `newUserDefault` 只有字段和前端列（`rbac.jsx:68`），**没有代码在创建用户时应用** |
| B4 CRTB | CONFIRMED | `types.go:78-84`；下游 ClusterRoleBinding `downstream_rbac.go:204-229`；不可达时 Pending `:96,126` | — |
| B5 PRTB | PARTIAL | `types.go:86-93`；Pending `downstream_rbac.go:137` | 主体不支持 ServiceAccount（Rancher 支持） |
| B6 下游 RBAC 同步 | PARTIAL | `downstream_reconcile.go` 含 21 处 reconcile | 自定义 RoleTemplate 的下游规则覆盖范围未能确定 |
| B6 impersonation | CONFIRMED | `packages/common/k8s/kubeconfig.go:297-302` 按用户与组复制 ImpersonationConfig | — |
| B9 创建者成为 owner | CONFIRMED（Project） | `project_resources.go:1629` ensureProjectOwnerBinding；条件 `project_conditions.go:13,175` | — |

#### 内置角色覆盖

Kcloude 已有 GlobalRole：admin、developer、viewer、standard-user、user、users-manage、roles-manage、authn-manage、settings-manage、catalog-manage、fleetworkspaces-manage、fleetworkspace-admin/member/readonly、nodes-manage、nodes-view、projects-create、projects-view、clusterroletemplatebindings-manage/view、storage-manage、cluster-owner、cluster-member、cluster-admin、project-owner、project-member、read-only。
缺：restricted-admin、user-base、clusters-create、nodedrivers-manage、kontainerdrivers-manage、features-manage、clustertemplates-create、clustertemplaterevisions-create、view-rancher-metrics。

Kcloude 已有 RoleTemplate：cluster-admin、cluster-owner、cluster-member、clusterroletemplatebindings-manage/view、nodes-manage/view、projects-create/view、storage-manage、project-owner、project-member、read-only、admin、edit、view、workloads-manage。
缺：backups-manage、clustercatalogs-manage/view、create-ns、workloads-view、ingress-manage/view、services-manage/view、secrets-manage/view、configmaps-manage/view、persistentvolumeclaims-manage/view、serviceaccounts-manage/view、projectroletemplatebindings-manage/view、project-monitoring-readonly、monitoring-ui-view、events-view（navlinks-* 属 UI 扩展，不纳入）。

### D.3 Project / 配额

| 编号 | 结论 | 证据 | 缺口 |
| --- | --- | --- | --- |
| C2 Default/System Project、creator owner | CONFIRMED | `project_conditions.go`；现有计划 §4.0 | — |
| C3 Project 总配额校验 | CONFIRMED | `project_resources.go:1068-1114`（Namespace 配额之和不得超过 Project 总量） | — |

### D.4 导入集群

| 编号 | 结论 | 证据 | 缺口 |
| --- | --- | --- | --- |
| D1 注册 Token | CONFIRMED | `services/cluster/cmd/server/registration.go:29-31`（1 分钟–7 天，默认 1 小时）、`:63` sha256、`:135` 一次性消费 | — |
| D2 kubeconfig Token | CONFIRMED | `services/system/cmd/server/kubeconfig_tokens.go:24-25,61`（30 天/最长 90 天）；网关逐请求校验 `services/gateway/cmd/server/kubeconfig_proxy.go:44,155`，注入可信身份 `:231-234` | — |
| D3 删除清理 | CONFIRMED | `services/cluster/cmd/server/cleanup_p2.go:23-47`（重试 3 次）、`:56-58` 删除 Agent CRB | — |
| D4 drain | CONFIRMED | `services/cluster/cmd/server/k8s.go:150-173`（blockedReasons、429/Conflict 退避） | — |
| D5 K3s/RKE2 升级 | CONFIRMED | `services/cluster/cmd/server/upgrade_actions.go:25-30,142,162,228`（未装 system-upgrade-controller 明确报错） | Rancher 在开启 managed-system-upgrade-controller 时会自动安装，Kcloude 只拒绝（见 D21） |

## P7 进展摘要（2026-12-29）

- 已实现并验收：设置注册表（81 键）与 6 个旧键清理、26 个 Feature Flag 及依赖/锁定、Rancher 设置键逐项定级（`docs/P7_SETTINGS_CLASSIFICATION.md`）、API Token 继承/集群范围/TTL/禁用删除、用户偏好与属性、RoleTemplate 字段与内置角色补齐、PRTB ServiceAccount 主体、管理员 impersonation 与 `kcloude-platform-admin` 绑定、托管 RBAC 资源保护、旧角色 `developer/viewer/standard-user` 下线、集群 `resourceStats`/`componentStatus` 与 `exportYaml`、CRD/APIService、工作负载 sidecar/exec 别名/YAML 服务端 dry-run+diff/健康条件/公共端点、Agent informer 新增资源与 5 分钟 resync、Service ExternalName 与端点视图、Secret values 按 `secrets get` 授权、C10 默认资源限制校验、C12 Project 删除解除归属、通知中心与 5 类通知创建、审计级别 0–3/脱敏/轮换/Webhook 转发、品牌设置前端渲染。
- 仍待完成/未验收项见 `docs/PENDING_ACCEPTANCE.md`，包括：真实 rke2、restricted-admin 细粒度矩阵、aggregatedroletemplates 下游验收、SUC 自动安装、webhook 27 条逐条对照、Service matchExpressions、PVC/StorageClass 与 Ingress 自动域名 OrbStack 验收、真实通知事件源触发、Kafka/Syslog 审计转发、假成功全量检查与权限矩阵总回归。

## P9 进展摘要（2026-12-29）

- 已实现并验收（模拟云）：Kontainer 驱动（内置 aks/eks/gke + 动态 + 启停/刷新/校验和/删除保护）、AKS/EKS/GKE REST 适配器与凭据校验、托管集群创建/导入/更新/刷新/删除、节点池归一化与伸缩、版本升级与失败回滚、EKS/GKE kubeconfig Token 续期、条件与落库 operation 重试、云凭据与 kubeconfig 加密脱敏、RBAC（`kontainerdrivers-manage`、`clusters-create` 只读驱动）、`*-refresh` 设置与前端三 Tab 页面构建。
- 未完成/未验收项见 `docs/PENDING_ACCEPTANCE.md`：真实 AKS/EKS/GKE 云 API 与凭据、真实云端 kubeconfig/资源同步、真实云删除/导入/升级回滚、高级配置字段真实生效、前端浏览器验收、M06/M08 operator 方案、M05 命令式 API 扩展与字段全集、C08 集群级 `enableNetworkPolicy`、多实例控制器协调。

## P10 进展摘要（2026-12-30）

- 已实现并本地验收：workload 统一 `cluster-tools` 目录/values-schema/install/upgrade/configure/uninstall/remove-crds/launch 与 `/v1/tool-proxy` 代理、`workload_helm_operations` 落库操作队列；Monitoring/Logging/alerting-drivers 入口迁移且旧 `/api/observability/stacks*` 委托兼容；Istio VirtualService/DestinationRule 与 Gatekeeper ConstraintTemplate/Constraint 专属页面/API；Feature `istio-virtual-service-ui` 默认开启与迁移脚本；RBAC 新资源与 cluster-member 只读；前端集群工具/Istio/Gatekeeper 页面与路由菜单。
- OrbStack 真实验收：Monitoring 状态、Logging 全生命周期、alerting-drivers 安装、Istio 安装/配置与 VS/DR CRUD/kubectl/Feature 开关、Gatekeeper 安装/模板/约束 CRUD 与真实 Pod 拒绝/放行、NeuVector Manager UI 代理 200；Longhorn/NeuVector 完整就绪受本地环境/日期限制未通过。
- Docker Desktop 迁移后复验：Monitoring、Logging 全生命周期、Istio 与 Gatekeeper（含真实 Pod 拒绝/放行）通过；alerting-drivers 因 amd64-only 镜像在 arm64 节点被 kubelet 拒绝、NeuVector/Longhorn 沿用已知限制。详见 `docs/P10_IMPLEMENTATION_NOTES.md` 与 `docs/PENDING_ACCEPTANCE.md`。

## 2026-12-30 本地缺口收尾摘要

- P8 前端：补齐 RKE2/K3s 供给集群、机器配置、集群模板、机器、etcd 快照与轮换页面、路由与菜单；P8 API 本地运行时复验与测试数据清理通过；`npm run build` 通过。
- C08：实现集群级 `enableNetworkPolicy`，Docker Desktop 运行时验证策略删除/重建与用户策略保留。
- P7：`authorization-cache-ttl-seconds` / `authorization-deny-cache-ttl-seconds` 已接入 auth 授权缓存。
- 浏览器交互验收与其余未验收项继续维护在 `docs/PENDING_ACCEPTANCE.md`。
