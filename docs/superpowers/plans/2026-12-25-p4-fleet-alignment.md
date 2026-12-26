# P4 Fleet Alignment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 完成 P4 剩余范围：在现有导入集群上接入真实 Rancher Fleet 组件，提供 GitRepo/Bundle/BundleDeployment/ClusterGroup/Cluster 的真实 CRD 管理、Workspace RBAC、目标集群映射、状态与 drift/重试能力，并继续保留 Kcloude 自有 GitOps 与发布管理。

**Architecture:** 新建独立的 `kcloude-fleet` 服务（端口 9012），通过管理集群中的真实 Fleet CRD 和 Fleet controller/agent 执行业务；MySQL 只保存 Fleet 管理集群选择与异步安装状态，不保存伪造的 Bundle/GitRepo 状态。Gateway 继续做统一认证与 RBAC 转发，Auth 负责把 `inheritedFleetWorkspacePermissions` 下发为管理集群内的 Fleet Workspace RoleBinding，Fleet 服务对用户触发的 CRD 操作继续使用 Kubernetes impersonation。

**Tech Stack:** Go 1.26、Hertz、client-go dynamic/typed、Helm SDK v3.22.2、Rancher Fleet APIs v0.12.0、Rancher Fleet chart `106.0.0+up0.12.0`、MySQL 8、React/Vite/Ant Design。

**Spec:** [Rancher Business Alignment Plan](../../RANCHER_BUSINESS_ALIGNMENT_PLAN.md) §7；版本基线 Rancher v2.11.0。

## Global Constraints

- Rancher 业务语义优先；保持 Kcloude 自己的 Ant Design 页面风格，不复制 Rancher UI。
- 仅支持导入现有集群；不实现集群创建或云厂商 Node Pool。
- Fleet 状态、Bundle、BundleDeployment、GitRepo、Cluster、ClusterGroup 以真实 Kubernetes CRD 为事实源，禁止用 MySQL 伪造成功状态。
- 用户请求必须使用 Kubernetes impersonation；下游 RBAC 是最终权限边界。平台后台控制器的内部注册任务使用受限服务身份并记录原因。
- Kcloude 自有 `delivery_gitops_apps` / `delivery_releases` 业务必须保留，UI/API 明确标注为非 Fleet 模式。
- `fleet-local` 是管理集群保留 Workspace，不允许普通 Workspace 角色修改。
- 新功能按 TDD 先写失败测试再实现；最终必须通过 `scripts/test-all.sh`、`scripts/build-all.sh`、前端 build、`git diff --check` 和 OrbStack 真实测试。
- 临时 MySQL 库、Namespace、Fleet 组件、CRD、Git 服务、进程和测试资源必须清理。

## Review Focus

1. 非管理员 workspace 用户访问 `fleet-local` 或自己未绑定的 workspace 时，既不能读取状态也不能写入 GitRepo。
2. Fleet CRD/管理组件未安装、管理集群不可达或 CRD 缺失时，API 必须返回明确错误/未安装状态，不能显示伪造 Active。
3. GitRepo 的 `forceSyncGeneration`、暂停/恢复、修改/删除必须真实 patch Kubernetes CRD，且不能影响 Kcloude 自有 GitOps 表。
4. BundleDeployment 漂移必须来自真实 `status.modifiedStatus`，启用 `correctDrift` 后由 Fleet agent 真正纠正，不能伪造 OutOfSync/Ready。
5. Kcloude 自有 GitOps 与发布页面、API、表结构保持一致且在菜单中与 Fleet 明确区分。

---

### Task 1: Fleet 服务模块、管理设置与真实组件安装

**Files:**
- Create: `kcloude-fleet/go.mod`, `kcloude-fleet/Dockerfile`
- Create: `kcloude-fleet/cmd/server/main.go`
- Create: `kcloude-fleet/cmd/server/fleet_management.go`
- Create: `kcloude-fleet/cmd/server/fleet_helm.go`
- Create: `kcloude-fleet/cmd/server/fleet_management_test.go`
- Modify: `go.work`, `kcloude-gateway/cmd/server/main.go`（`Services["fleet"]` 默认 `http://127.0.0.1:9012`）
- Modify: `backend/deploy/scripts/gen-seed.mjs`（新增 `fleet_settings`，identity `name`）
- Modify: `kcloude-common/crud/crud.go` 或 `backend/deploy/mysql/init/01_schema.sql` 仅通过生成器同步表结构

**Interfaces:**
- Consumes: `kcloude-common/crud` 路由与钩子；`kubeclient.ClientsForClusterFromContext`；Helm SDK。
- Produces:
  - `fleetSettingsResource() *crud.Resource`，表 `fleet_settings`，全局资源，`name` 固定为 `default`。
  - `fleetChartSpecs() []fleetChartSpec`，固定 Rancher v2.11 Fleet chart 版本 `106.0.0+up0.12.0`，URL 指向 `https://charts.rancher.io/assets/...`。
  - 设置行动作：`install`、`status`、`uninstall`；安装和卸载异步返回 `Pending`，状态写回设置行，真实安装状态通过 `status` 查询 CRD/Deployment/Helm Secret。
  - 字段：`managementCluster`（必填且创建后不可静默改到其他集群）、`defaultWorkspace` 默认 `fleet-default`、`fleetVersion`、`installStatus`、`installMessage`。

- [ ] **Step 1: 写失败测试**
  - `TestFleetChartSpecsPinRancherV211Version` 断言两个 chart 名称 `fleet-crd`、`fleet`，版本均为 `106.0.0+up0.12.0`。
  - `TestPrepareFleetSettingDefaultsAndRejectsMissingCluster` 断言空名称归一化为 `default`、缺少 `managementCluster` 报错、默认 workspace 为 `fleet-default`。
  - `TestFleetChartValuesUseBootstrapLocalCluster` 断言安装 values 启用 Fleet bootstrap、`bootstrap.namespace=fleet-local`、`bootstrap.agentNamespace=cattle-fleet-local-system`。
- [ ] **Step 2: 运行 `go test ./cmd/server -run 'TestFleetChart|TestPrepareFleetSetting' -count=1`，确认因函数缺失失败。**
- [ ] **Step 3: 实现模块与异步安装**
  - `install` 动作先校验设置和管理集群可访问，写入 `Pending` 保存后启动后台任务；任务使用提交者身份 context。
  - 下载并解析 `fleet-crd`、`fleet` chart，先安装 CRD chart 再安装 Fleet chart；使用 Helm Secret driver，创建 `cattle-fleet-system`，设置 `bootstrap.enabled=true`。
  - 成功后写 `Succeeded` 与消息；失败写 `Failed` 与真实错误；并发安装使用互斥锁拒绝重复任务。
  - `status` 查询 Fleet CRD、`cattle-fleet-system` Deployments、`fleet-local` Cluster 与 Helm release 状态，返回真实 `installed/ready/crds/deployments/localCluster/version`。
  - `uninstall` 异步卸载 `fleet` 和 `fleet-crd`，不删除目标业务 Namespace，完成后更新设置行。
- [ ] **Step 4: 运行同一测试命令，期望 PASS；再运行 `go test ./... -count=1`。**
- [ ] **Step 5: 暂不提交，保持工作树连续实施后续任务。**

### Task 2: Fleet 真实 CRD API 与目标集群/漂移动作

**Files:**
- Create: `kcloude-fleet/cmd/server/fleet_resources.go`
- Create: `kcloude-fleet/cmd/server/fleet_handlers.go`
- Create: `kcloude-fleet/cmd/server/fleet_resources_test.go`
- Modify: `kcloude-fleet/cmd/server/main.go`（注册 `/api/fleet/*` 自定义路由）

**Interfaces:**
- Consumes: Task 1 的 `loadFleetSettings`、`fleetClientsForCluster`。
- Produces:
  - GVR 常量：`fleet.cattle.io/v1alpha1` 下的 `gitrepos`、`bundles`、`bundledeployments`、`clustergroups`、`clusters`。
  - `validateGitRepoRequest(body map[string]any) error`：校验 workspace、repo URL、targets、paths 不越界、pollingInterval。
  - `fleetGitRepoTargets` 支持 `clusterName`、`clusterGroup`、`clusterSelector`、`clusterGroupSelector`。
  - `fleetResourceView(kind string, obj *unstructured.Unstructured) map[string]any`：返回真实 spec/status/conditions/display/summary，禁止生成假状态。
  - 路由：
    - `GET/POST /api/fleet/workspaces`，`DELETE /api/fleet/workspaces/:name`
    - `GET/POST /api/fleet/git-repos?workspace=...`，`PUT/DELETE /api/fleet/git-repos/:namespace/:name`
    - `POST /api/fleet/git-repos/:namespace/:name/{sync,pause,resume}`
    - `GET /api/fleet/bundles?workspace=...`
    - `GET /api/fleet/bundle-deployments?workspace=...`
    - `POST /api/fleet/bundle-deployments/:namespace/:name/correct-drift`，body `{enabled: bool}`
    - `GET/POST /api/fleet/clusters?workspace=...`，`POST /api/fleet/clusters` 注册现有 Kcloude 集群
    - `GET/POST /api/fleet/cluster-groups?workspace=...`，`PUT/DELETE /api/fleet/cluster-groups/:namespace/:name`
  - Posting a GitRepo with optional `username`/`password`/`sshPrivateKey` creates a workspace Secret and sets `spec.clientSecretName`; response never returns credentials.

- [ ] **Step 1: 写失败测试**
  - `TestValidateGitRepoRequestRequiresTargetAndSafePolling` 覆盖空 targets、`../` path、非法 polling interval、合法 clusterSelector。
  - `TestFleetResourceViewUsesRealGitRepoStatus` 使用 unstructured 对象断言 `commit/readyClusters/desiredReadyClusters/state/conditions` 来自 status。
  - `TestFleetForceSyncIncrementsGeneration` 用 `dynamic/fake` 创建 GitRepo，调用 patch 逻辑后断言 `spec.forceSyncGeneration` 从 0 变为 1。
  - `TestFleetBundleDeploymentDriftComesFromModifiedStatus` 断言 `modifiedStatus` 非空时 `drift=true/state=OutOfSync`，为空且 `nonModified=true` 时 `drift=false`。
  - `TestFleetListBundleDeploymentsUsesBundleNamespaceLabel` 验证按 workspace 标签过滤，不返回其他 workspace 的对象。
- [ ] **Step 2: 运行 `go test ./cmd/server -run 'TestValidateGitRepo|TestFleetResource|TestFleetForce|TestFleetBundleDeployment|TestFleetListBundle' -count=1`，期望失败。**
- [ ] **Step 3: 实现 dynamic CRUD、workspace 校验、Secret 创建、目标注册与动作**
  - 每个用户触发的 list/get/create/update/delete/patch 都调用 `kubeclient.ClientsForClusterFromContext`，保留 impersonation。
  - `sync` 做 JSON patch 增加 `spec.forceSyncGeneration`；`pause/resume` patch `spec.paused`；`correct-drift` patch BundleDeployment `spec.correctDrift`。
  - `POST /api/fleet/clusters` 读取目标集群 kubeconfig，调用管理集群 dynamic/typed client 创建 `value` Secret 与 Fleet Cluster；管理集群本地目标由 Fleet bootstrap 创建，重复注册返回冲突；目标必须是现有 Kcloude 导入集群。
  - Workspace 创建以管理集群 Namespace + `kcloude.io/fleet-workspace=true` 标签实现；拒绝创建/删除 `fleet-local`。
- [ ] **Step 4: 运行测试命令期望 PASS；运行 `go test ./... -count=1`。**
- [ ] **Step 5: 暂不提交。**

### Task 3: Fleet Workspace RBAC、GlobalRole 继承权限与 Gateway 传递

**Files:**
- Modify: `kcloude-auth/internal/rbac/types.go`（新增 `FleetWorkspacePermission`、`InheritedFleetWorkspacePermissions`、`ScopeFleetWorkspace`、`Decision.Workspaces/AllWorkspaces`）
- Modify: `kcloude-auth/internal/rbac/builtin.go`（新增 Fleet 内置 GlobalRole）
- Modify: `kcloude-auth/internal/rbac/permission.go`（Fleet 资源映射）
- Modify: `kcloude-auth/internal/rbac/authorize.go`（workspace scoped 授权）
- Modify: `kcloude-auth/internal/rbac/rbac_test.go`
- Modify: `kcloude-gateway/cmd/server/authorize.go`、`kcloude-gateway/cmd/server/authorize_test.go`
- Modify: `kcloude-common/middleware/identity.go` 仅当需要把允许 workspace 传给下游时

**Interfaces:**
- Consumes: 现有 `AuthorizeRequest`、`PermissionForRequest`。
- Produces:
  - 内置角色：`fleetworkspaces-manage`、`fleetworkspace-admin`、`fleetworkspace-member`、`fleetworkspace-readonly`。
  - `fleet-gitrepos`、`fleet-bundles`、`fleet-bundle-deployments`、`fleet-cluster-groups`、`fleet-clusters`、`fleet-workspaces` 权限映射。
  - `ScopeFleetWorkspace = "fleet-workspace"`；Authorize 对非 admin 用户仅允许 `fleet-local` 之外的 workspace，并按 `InheritedFleetWorkspacePermissions.ResourceRules` 匹配资源动词；workspace 列表按 `WorkspaceVerbs`。
  - Gateway 从 query/body 提取 `workspace` 加入 `rbac.Authorize` payload；`/api/fleet/` 不受 cluster whitelist 误判。

- [ ] **Step 1: 写失败测试**
  - `TestFleetPermissionMapping` 覆盖工作区、GitRepo、BundleDeployment、correct-drift、fleet-local 保留路径映射。
  - `TestFleetWorkspaceInheritedPermissions` 断言 `fleetworkspace-member` 可创建 GitRepo、不能删除 Cluster；`readonly` 只能读；`fleet-local` 非 admin 拒绝。
  - `TestFleetWorkspaceRequiresExplicitWorkspaceForScopedResource` 断言无 workspace 查询的 GitRepo 请求被拒绝。
  - `TestFleetWorkspaceAdminCanCreateWorkspace` 断言 `fleetworkspaces-manage` 可以创建/删除 workspace，而普通 workspace member 不行。
- [ ] **Step 2: 运行 `go test ./internal/rbac ./cmd/server -run 'TestFleet' -count=1` 和 Gateway 测试，期望失败。**
- [ ] **Step 3: 实现 RBAC 数据和 Authorize 分支，并保持 cluster/project 逻辑不变。**
- [ ] **Step 4: 运行测试命令期望 PASS；运行 auth/gateway 全量测试。**
- [ ] **Step 5: 暂不提交。**

### Task 4: Fleet Workspace 下游 Kubernetes RBAC 同步

**Files:**
- Create: `kcloude-auth/cmd/server/fleet_workspace_rbac.go`
- Create: `kcloude-auth/cmd/server/fleet_workspace_rbac_test.go`
- Modify: `kcloude-auth/cmd/server/main.go`（启动同步循环；增加 internal refresh 端点供测试/立即同步）
- Modify: `kcloude-auth/internal/rbac/store.go`（暴露带 Fleet 权限的 GlobalRoleBinding 查询）
- Modify: `kcloude-common/k8s/kubeconfig.go` 仅当需要可注入测试客户端时做最小抽象

**Interfaces:**
- Consumes: Auth 的 `security_global_roles` / `security_global_role_bindings`、`kubeutil.ClientsForCluster`、`fleet_settings.managementCluster`。
- Produces:
  - `fleetWorkspaceRules(role *rbac.GlobalRole) []rbacv1.PolicyRule`
  - `reconcileFleetWorkspaceBindings(ctx context.Context, conn *sql.DB, managementCluster string) error`
  - 管理集群中为每个 Fleet Workspace Namespace（标签 `kcloude.io/fleet-workspace=true`，排除 `fleet-local`）维护带 `kcloude.io/managed=true` 的 RoleBinding 和角色 ClusterRole。
  - 启动同步间隔 `FLEET_RBAC_SYNC_INTERVAL`（默认 30s）；管理集群从 `FLEET_MANAGEMENT_CLUSTER` 优先，否则读取 `fleet_settings.default.managementCluster`。
  - `POST /internal/rbac/fleet-workspace-sync`（内部令牌保护）立即触发一次同步，供 Fleet 服务创建 Workspace 后调用。

- [ ] **Step 1: 写失败测试**
  - `TestFleetWorkspaceRulesMirrorInheritedPermissions` 断言 `fleetworkspace-member` 生成 `fleet.cattle.io/gitrepos` 写规则和 `bundles` 写规则，只读角色只生成 get/list/watch。
  - `TestReconcileFleetWorkspaceBindingsCreatesAndCleansRoleBindings` 使用 fake typed Kubernetes client 与管理集群名，验证创建 RoleBinding、覆盖已有 subjects、清理已删除绑定的托管 RoleBinding，且跳过 `fleet-local`。
  - `TestFleetWorkspaceRBACIgnoresMissingManagementCluster` 断言无 Fleet 配置时返回 nil 且不产生写操作。
- [ ] **Step 2: 运行 `go test ./cmd/server -run 'TestFleetWorkspace' -count=1`，期望失败。**
- [ ] **Step 3: 实现同步与循环，使用服务身份访问管理集群，所有创建资源带托管标签。**
- [ ] **Step 4: 运行测试命令期望 PASS；运行 auth 全量测试。**
- [ ] **Step 5: 暂不提交。**

### Task 5: Kcloude 风格 Fleet 页面与自有 GitOps/发布边界

**Files:**
- Create: `kcloude-web/src/pages/fleet.jsx`
- Modify: `kcloude-web/src/App.jsx`（新增 `/delivery/fleet`）
- Modify: `kcloude-web/src/menu.jsx`（应用交付分组新增 Fleet，GitOps/发布标签明确为 Kcloude 自有）
- Modify: `kcloude-web/src/api/client.js`（Fleet custom request helper，如需要）
- Modify: `kcloude-web/src/pages/delivery.jsx`（标题/描述明确“Kcloude 自有 GitOps/发布，不是 Fleet”）

**Interfaces:**
- Consumes: Task 1/2 的 `/api/fleet/fleet-settings`、workspaces、git-repos、bundles、bundle-deployments、clusters、cluster-groups。
- Produces:
  - `Fleet` 页面：
    - 管理状态卡片：管理集群、安装/升级/卸载、CRD/Controller/Agent 状态；
    - Workspace 选择器；
    - GitRepo 列表/创建/编辑/同步/暂停/恢复/删除，展示 commit、ready/desired clusters、conditions；
    - Cluster/BundleDeployment 列表，展示 status、drift 和 correct-drift 开关；
    - ClusterGroup 列表/创建/删除，展示选择器与 clusterCount。
  - 页面文案明确 Fleet 是 Rancher Fleet 多集群 GitOps，Kcloude 自有 GitOps/发布保留在各自页面。

- [ ] **Step 1: 先运行 `npm run build` 记录当前基线通过。**
- [ ] **Step 2: 实现页面和菜单；所有按钮直接调用真实 Fleet API，失败时展示 API 错误，不生成假状态。**
- [ ] **Step 3: 运行 `npm run build`，期望 PASS；检查页面没有复制 Rancher UI。**
- [ ] **Step 4: 暂不提交。**

### Task 6: 文档、Schema 与 OrbStack 真实验收

**Files:**
- Modify: `docs/RANCHER_BUSINESS_ALIGNMENT_PLAN.md`
- Modify: `docs/RANCHER_FEATURE_GAP_ANALYSIS.md`
- Modify: `backend/.env.example`、`backend/README.md`
- Modify: `backend/deploy/mysql/init/01_schema.sql`（运行生成器）
- Modify: `kcloude-fleet/Dockerfile`（仅必要运行时依赖）

**Interfaces:**
- Consumes: Tasks 1-5 的所有接口与页面。
- Produces: 可复现的配置说明、实际验收证据和边界声明。

- [ ] **Step 1: 运行生成器 `node backend/deploy/scripts/gen-seed.mjs`，确认 `fleet_settings` 表进入初始化 SQL。**
- [ ] **Step 2: 启动临时 MySQL 库与 auth/cluster/fleet/gateway 服务，导入 OrbStack 集群。**
- [ ] **Step 3: 通过 API 创建 Fleet 设置并安装 Rancher v2.11 对应 Fleet chart；等待真实 CRD、Fleet controller、GitJob 和 local Fleet Agent Ready。**
- [ ] **Step 4: 启动集群内可达的本地 Git 仓库；创建 `fleet-local` GitRepo 指向 `local` Cluster，验证 Bundle、BundleDeployment、目标 Namespace 中真实 ConfigMap 创建且状态 Ready。**
- [ ] **Step 5: 修改 Git 提交验证自动同步；暂停 GitRepo 后修改 Git 验证不更新、恢复后更新；手动修改目标 ConfigMap 验证 drift 出现在 `status.modifiedStatus`，启用 correct-drift 后 Fleet agent 恢复资源。**
- [ ] **Step 6: 创建测试 Workspace 与非 admin 用户，分别绑定 `fleetworkspace-member`/`readonly`，验收 Kcloude RBAC、impersonation 和下游 RoleBinding；验证 `fleet-local` 与未绑定 workspace 被拒绝。**
- [ ] **Step 7: 运行 `bash scripts/test-all.sh`、`bash scripts/build-all.sh`、`npm run build`、`git diff --check`、`node --check backend/deploy/scripts/gen-seed.mjs`。**
- [ ] **Step 8: 卸载 Fleet、删除测试 CRD/Namespace/Workspace/用户、临时库、Git 服务、服务和临时文件，确认端口与集群恢复。**
- [ ] **Step 9: 更新两份 Rancher 对齐文档，记录实际验证结果和未覆盖边界。**

## Verification Boundaries

- OrbStack 只有一个导入集群；多集群目标选择通过真实 Fleet Cluster/ClusterGroup 数据和 RBAC 验证，不模拟第二个虚假集群。
- 本地 Fleet Git 仓库必须从集群内网络可达；不能把宿主机 `/tmp` 路径直接当成 Fleet 可克隆地址。
- 测试中的临时 MySQL 库、Fleet chart 安装、CRD、GitRepo、Bundle、BundleDeployment、Git 服务与 Namespace 全部在 Task 6 清理。
