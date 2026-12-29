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
