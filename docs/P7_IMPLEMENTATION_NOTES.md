# P7 实施与验收记录（2026-12-29）

对应计划：`docs/superpowers/plans/2026-12-27-remaining-execution-plan.md` §9。未完成/未真实验收项统一记录在 `docs/PENDING_ACCEPTANCE.md`，完成并验证后再从该文件删除。

## 已完成并验证

### 设置与 Feature Flag
- 新增 `settings_registry.go`：81 个设置键统一注册、默认值、类型/范围/枚举校验；`PUT /api/system/settings/:key` 拒绝未登记键；移除 6 个无消费方旧键。
- 新增 `system_features` 表与 `GET/PUT /api/system/features/:name`、`/internal/features`；26 个 Feature 分类、依赖校验、锁定校验（`token-hashing` 不可关）、`restartRequired`。
- 生成 `docs/P7_SETTINGS_CLASSIFICATION.md`：Rancher 附录 155 键逐项定级（实现/自有保留/不纳入）。
- 前端 `Settings.jsx` 移除旧 IdP 设置占位，改为认证源页面入口与新增会话/Token/密码设置；`security.jsx` 移除旧键弹窗，默认角色改为 `user`。
- 品牌设置 `ui-brand`、`ui-pl`、`ui-logo-*`、`ui-banner-*`、`ui-login-consent`、`ui-custom-links`、`ui-theme`、`ui-offline-preferred` 在 `AppLayout.jsx` / `Login.jsx` 渲染；`npm run build` 通过。
- 验收：注册表 81 键；Feature 26 项；非法设置值 400；锁定 Feature 409；依赖缺失 412；动态 Feature 切换成功。

### 用户、Token 与认证
- API Token 继承创建者权限与组、`clusterId` 单集群范围、`ttlMinutes` 上限、PUT/DELETE、`all=true`、`lastUsedAt` 节流、过期/吊销清理循环、旧版角色列表 Token 启动失效；迁移脚本给出手工清理 SQL。
- 用户偏好/属性表与接口、`refreshAuthProviderAccess`、`mustChangePassword`、`first-login`、`no-default-admin`、`password-min-length`、不活跃用户清理循环与用户删除级联清理。
- kubeconfig Token 设置与 `kubeconfig-generate-token` 消费；会话 TTL 优先读取 Rancher 键。
- 验收：Token 创建/列表脱敏/禁用/删除、TTL 超限 400、集群范围允许/越权 403、`lastUsedAt` 更新、禁用后 401；偏好读写、属性返回与刷新；审计中密码脱敏。

### RBAC
- RoleTemplate 新字段与校验；内置 GlobalRole/RoleTemplate 补齐；新用户默认 `user` 角色；`restricted-admin`；PRTB/CRTB ServiceAccount 主体；管理员 impersonation 与 `kcloude-platform-admin` 绑定 reconcile；`aggregatedroletemplates` Feature 下游聚合 ClusterRole；GlobalRole `inheritedClusterRoles`；`kcloude.io/managed=true` 下游 RBAC 资源保护；下线 `developer`/`viewer`/`standard-user`（内置规则、种子、迁移、网关旧分支、旧绑定清理）。
- 验收：全局角色 20 个且旧角色不存在；角色模板 33 个（含 `create-ns`、`workloads-view`）；PRTB ServiceAccount 绑定 `Active`；通用接口修改托管 ClusterRoleBinding 返回 403；OrbStack `kcloude-platform-admin` 绑定 admin。

### 集群、资源与存储
- 集群 `resourceStats`/`componentStatus`、`exportYaml`/`importYaml`、Agent manifest 自定义/TLS 校验/调度 Feature、CRD CRUD 与 cascade 策略、APIService 状态。
- 工作负载多容器 sidecar、`exec`/`execTicket` 别名、YAML 服务端 dry-run + diff、健康条件/副本计数、公共端点动作、Windows 调度校验。
- Agent informer 增加 `namespaces`/`serviceaccounts`/`endpoints`，resync 5 分钟。
- Service `ExternalName`、labels 修正、端点视图；Ingress 空 host 自动生成；PVC `volumeMode`/`dataSource`/`selector`；StorageClass `mountOptions`/`allowedTopologies`；Secret `values` 按 `secrets get` 授权；C10 命名空间默认资源限制校验；C12 Project 删除保留成员命名空间并解除归属。
- 验收：OrbStack 创建 sidecar Deployment 并验证 K8s 两容器；YAML dry-run 返回 diff 且未创建对象；`exec` 动作别名；Endpoint 视图返回 ExternalName；C10 非法注解 400；C12 删除 Project 后命名空间保留且 projectId 标签/注解清除；CRD 28 项、APIService 30 项；集群统计与导出接口 200。

### 通知与审计
- `system_notifications` 表与 `GET /api/system/notifications?unread=`、`POST /:id/markRead`、`POST /markAllRead`；证书临期、CIS 扫描失败、备份 Stalled、升级失败、Agent 断连均接入 `/internal/notify`。
- 审计：网关全局审计中间件覆盖 `/api/*`、`/k8s/clusters/*`、`/v1/cluster-shell`、`/v1/pod-terminal`、`/v1/tool-proxy`；`audit-log-level` 0–3；请求/响应头与体脱敏；`audit-log-maxage/maxbackup/maxsize` 文件轮换；DB/ES 写入；Webhook/Syslog/Kafka 转发。
- 验收：5 类通知经 `/internal/notify` 创建并可列表/标记已读；审计级别 1/2/3 字段符合预期；登录请求体 `password=***`；真实本地 Webhook 收到转发审计事件且无明文密码；审计文件生成 `/tmp/kcloude-audit/audit.log`。

## 门禁
- `bash scripts/build-all.sh` 通过（16 模块）。
- `bash scripts/test-all.sh` 通过（含新增 `auditlog`、`k8s`、auth PRTB SA、cluster Agent TLS、workload pod spec 测试）。
- `cd kcloude-web && npm run build` 通过。

## 未完成与未验收
见 `docs/PENDING_ACCEPTANCE.md`。
## 2026-12-30 本地残余项收尾

- 授权缓存设置接线：`kcloude-auth` 新增 `rbac_cache.go`，`/internal/rbac/authorize` 读取 `authorization-cache-ttl-seconds` 与 `authorization-deny-cache-ttl-seconds`（默认 0 不缓存，TTL 配置每 15 秒刷新），允许/拒绝结果分别按对应 TTL 缓存，最大 5000 条并清理过期项；新增 `TestParseRBACCacheTTL`。
- 真实浏览器品牌/横幅验收、restricted-admin 细粒度矩阵、webhook 规则全集、`managed-system-upgrade-controller` 自动安装等仍保留在 `docs/PENDING_ACCEPTANCE.md`。

## 2026-12-30 本地收尾与运行时验收补充

- **kubeconfig Token 设置运行时验收**：临时设置 `kubeconfig-default-token-ttl-minutes=5` 后生成 kubeconfig 的 `expires` 约 5 分钟后；设置 `kubeconfig-generate-token=false` 后生成动作返回 400「平台已禁用 kubeconfig 内嵌 Token」；已恢复 `43200` 与 `true`。
- **RBAC 单测与系统账号白名单**：`kcloude-auth/internal/rbac/global_access_test.go` 补齐 restricted-admin 矩阵、全局命名空间访问与 `inheritedClusterRules` 单测；`system_account.go` 实现 `system://` 动作白名单并拒绝越界路径/动作，`/internal/rbac/authorize` 拒绝系统账号时写审计，新增 `system_account_test.go`。修复全局角色规则匹配后未对全部 scope 生效的问题。
- **P7 webhook 规则全集**：`docs/P7_WEBHOOK_RULES.md` 完成 27 个唯一 GVR 对照（2 项 not-applicable：`clusterproxyconfigs`、`clusterauthtokens`）。补充 `nodedriver` 被机器池/集群引用时禁止删除（`kontainerdriverUsageCount`），`RoleTemplate` 增加 `administrative` 仅 cluster context 校验与删除前 GlobalRole `inheritedClusterRoles` 引用检查（`roleTemplateInheritedReference`），新增 `TestValidateRoleTemplateAdministrative`；剩余差异（LDAP 属性/过滤器、引用检查未单测/运行时）见 PENDING。
- **集群管理运行时**：`importYaml` 导入更新集群 description/cni 返回 200；`agentDeploymentCustomization`（`imagePullPolicy: Always`、`priorityClassName: high-priority`）、`agentEnvVars`（`value`/`valueFrom`）与 `agent-tls-mode=system-store`（`KCLOUDE_TLS_MODE`）注入 Agent manifest 已运行时核对；`managed-system-upgrade-controller` 自动安装实现并通过内部接口在 Docker Desktop 安装 `system-upgrade-controller 106.0.0`（`cattle-system` Ready 1/1、`plans.upgrade.cattle.io` CRD 存在），`upgradeKubernetes` 缺 CRD 自动安装重试路径新增单测。
- **审计转发运行时**：Syslog UDP `127.0.0.1:5514` 收到登录失败审计事件（`action=POST /api/auth/login`、`result=拒绝`）；修复 Kafka 转发缺少初始化/发布的问题后，`kcloudde.audit` 消费到同一登录失败事件；`auditForwardType` 枚举为小写 `syslog`/`webhook`/`kafka`。测试后已清理设置。
- **品牌/横幅/Logo/登录声明/自定义链接**：新增公开接口 `GET /api/system/settings-public`（system 服务只返回白名单 UI 键，gateway 公开代理），登录页改用 `loadPublicSettings()` 修复未登录读取品牌设置 401 的问题；浏览器验收 `ui-brand`、`ui-pl`、`ui-banner-header`、`ui-login-consent`、`ui-logo-light`（Logo `<img>` 渲染）与 `ui-custom-links`（页脚链接渲染）均显示正常并留截图，测试后恢复原值。
- **默认值一致性**：核对 `auditRetention` 默认 `365 天`、`mfa` 默认 `true` 前后端一致；`license` 使用独立 `/api/system/license` 接口与前端默认「未配置」一致。
- **决策**：工作负载 `terminal` 旧动作名保留为兼容别名（前端已使用 `exec`/`execTicket`），不彻底下线。
- **浏览器 smoke 修复**：发现并修复 `/provisioning/provisioned` 表格直接把 `status` 对象渲染到 `StatusTag` 导致 React 崩溃的问题（新增 `statusText()` 归一化 `phase/status`）。

## 2026-12-31 游客体验账号

- 新增内置游客账号 `guest`（密码 `admin12345`，登录页明文展示），内置全局角色 `guest`：可查看全部资源、创建业务资源；`Authorize` 对游客强制仅允许 `get/list/watch/create`，拒绝 update/delete 及个人资料/MFA/密码写入，允许退出登录；`EffectiveIdentity` 对游客返回集群范围 `全部`；系统强制 MFA 对游客豁免，游客可直接登录。
- 下游 Kubernetes 同步 `kcloude-guest` ClusterRole 与 ClusterRoleBinding：全部资源只读，仅允许创建业务资源（Deployments/StatefulSets/DaemonSets/Jobs/CronJobs/Pods/Services/Ingress/NetworkPolicy/ConfigMap/Secret/PVC/PV/StorageClass/VolumeSnapshot/ServiceMonitor/PodMonitor/PrometheusRule/Istio/Gatekeeper 等），不包含 update/delete/RBAC 写权限。
- 登录页底部展示游客账号密码与「填入游客账号」按钮；游客登录后显示完整菜单（含用户与角色、系统设置），便于展示全部功能。
- 验收：API 游客登录无需 OTP；`GET` 概览/集群/工作负载/设置/用户/全局角色/供给集群等返回 200；游客创建 ConfigMap 返回 201；更新/删除 ConfigMap、修改个人资料、修改系统设置、创建用户均返回 403；退出登录 200；浏览器验证登录页提示、填入登录、完整菜单与页面加载通过，测试 ConfigMap 已清理。
