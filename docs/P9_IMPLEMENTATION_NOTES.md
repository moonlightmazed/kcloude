# P9 实施与验收记录（2026-12-29）

对应设计：`docs/P9_DESIGN.md`；对应计划：`docs/superpowers/plans/2026-12-27-remaining-execution-plan.md` §7（M01–M08、D13）。未完成与未真实验收项统一记录在 `docs/PENDING_ACCEPTANCE.md`，完成并验证后再从该文件删除。

## 已完成并验证

### 服务、数据与接入

- 复用 `kcloude-provisioning`（9013，模块 `provisioning`），按 Q7 自研控制器直接调用云 REST 适配器，不安装 operator chart。
- 新增 `provisioning_kontainer_drivers` 表（`gen-seed.mjs` 已更新并重新生成 `01_schema.sql`，共 77 张表）；新增 `backend/deploy/mysql/migrations/20261231_p9.sql`（新表 + `aks-refresh`/`eks-refresh`/`gke-refresh` 默认 300 秒、0 关闭），已在本地库应用。
- 托管集群复用 `provisioning_clusters`（`hosted=true`），云凭据复用 P8 的加密存储与脱敏；平台集群记录复用 `cluster_clusters`（新建 `importMode=hosted`，导入 `importMode=kubeconfig`）。
- `kcloude-cluster` 内部接口支持托管集群创建/更新（`importMode`、`kubeconfigEnc`、版本/端点等）且响应隐藏 `kubeconfigEnc`；`sync.go` 对无 kubeconfig 的 hosted 集群跳过同步并标记 Pending；清理流程将 hosted 纳入容错清理并跳过 `deleteAgentSystemNamespace`。
- RBAC：`kcloude-auth/internal/rbac` 新增 `kontainer-drivers -> kontainerdrivers` 映射与资源别名；`clusters-create` 增加 `kontainerdrivers` 只读；`kontainerdrivers-manage` 可管理驱动。
- 前端：新增 `kcloude-web/src/pages/provisioning.jsx`（托管集群 / 云凭据 / Kontainer 驱动三 Tab，创建/导入、更新、刷新、删除/移出平台、驱动管理，并标注「已实现、未真实验收」），路由 `/provisioning/clusters`、`/provisioning/drivers` 与菜单入口已接入。

### Kontainer 驱动（M01）

- 启动时幂等 seed 内置 `aks`、`eks`、`gke` 驱动；内置驱动可启停不可删除（删除返回 409）；动态驱动支持创建（`name`/`url`/`checksum`）、下载元数据、刷新、校验和校验失败记录 `lastError` 且保留旧 schema、启停、删除。
- 列表支持 `?active=true` 过滤；停用驱动在创建托管集群时返回 422；写操作写审计。
- 本地模拟验收通过：3 个内置驱动 active、停用 `eks` 后 active 列表不含 `eks` 且创建返回 422、重新启用、内置删除 409、动态驱动创建/刷新/校验和不匹配/删除。

### 托管集群（M02–M05、M07）

- 云适配器：`hostedCloudProvider` 接口（Create/Get/Update/Delete/Kubeconfig）与 AKS（Azure AD client credentials + ARM REST）、EKS（SigV4 + EKS REST + 本地 STS 预签名 `k8s-aws-v1` Token）、GKE（Service Account JWT RS256 + OAuth + GKE REST）客户端；支持环境变量 `AKS_API_BASE_URL`、`AZURE_AUTH_BASE_URL`、`EKS_API_BASE_URL`、`GKE_API_BASE_URL`、`GKE_AUTH_BASE_URL`。
- 创建/导入：校验集群名、驱动启用、云凭据存在且 provider 匹配（aks→azure、eks→amazonec2、gke→gce）与凭据归属、配置字段；创建平台集群记录与供给记录，写 create/import 意图与 generation，立即返回 201；后台控制器调云 API，成功回写端点/版本/节点池状态/条件与加密 kubeconfig。
- 条件与状态：`Created`、`Updated`、`Ready`、`Waiting`、`BackendUpdateSynced`、`FrontendUpdateSynced`；任务状态落 `provisioning_clusters.data.operation`，失败按 `PROVISIONING_RETRY_BASE`（默认 2s）退避最多 3 次。
- 更新：`PUT /api/provisioning/clusters/:id` 支持标签/描述、版本升级、`nodePools[]` 伸缩（count/min/max），写期望状态并 generation++；控制器下发云端，成功后写条件；升级失败重试耗尽后回滚期望版本到云端当前版本并写条件。
- 刷新：`POST /api/provisioning/clusters/:id/refresh` 与 `POST /:id/sync` 立即同步上游，数据库原子 claim（`refreshing/refreshStartedAt`）同步中返回 409；EKS/GKE 刷新时重新生成 kubeconfig Token 并回写平台记录；周期刷新按 `aks-refresh`/`eks-refresh`/`gke-refresh` 设置。
- 删除：`DELETE /api/provisioning/clusters/:id` 默认 `deleteFromCloud=true`，写 delete 意图，控制器调云 API 删除后清理平台记录与供给记录，失败可再次 DELETE 重试；`deleteFromCloud=false` 立即仅移出平台、保留云端集群。
- 本地模拟云验收通过：AKS 创建（条件全集、版本/端点、节点池状态、kubeconfig 加密与内部接口可解密、平台 hosted 记录）、更新伸缩/版本/标签、refresh 与同步中 409、更新失败重试后回滚到云端版本且保持 Active、导入 kubeconfig 模式与移出平台保留云端；EKS 创建/节点组/STS kubeconfig/更新伸缩/refresh 续期 Token/云端删除与平台记录清理；GKE 创建/版本/kubeconfig/更新伸缩/云端删除；凭据与 provider 不匹配 422；缺失导入失败条件与删除重试。

### 单测与门禁

- 新增 `kcloude-provisioning/cmd/server/hosted_test.go`：`TestKontainerDriverBuiltinsAndPayloadParsing`、`TestHostedConfigNormalizationHelpers`、`TestHostedCloudStateAndHelpers`、`TestHostedCloudProvidersWithMockAPI`、`TestHostedCloudProviderErrors`；覆盖驱动、配置归一化、AKS/EKS/GKE 模拟 API 全流程与错误路径、STS/SigV4/状态辅助。
- `kcloude-auth/internal/rbac` 新增权限映射与角色规则断言；`kcloude-cluster` 更新清理容错测试断言。
- `bash scripts/build-all.sh` 通过（17 个模块）。
- `bash scripts/test-all.sh` 通过（17 个模块；含新增 provisioning、RBAC、cluster 测试）。
- `cd kcloude-web && npm run build` 通过（仅 chunk 体积提示）。

### C08 集群级 enableNetworkPolicy（2026-12-30 补齐）

- `kcloude-provisioning` 创建/更新供给集群时把 `enableNetworkPolicy` 同步写入平台 `cluster_clusters`；`kcloude-cluster` 内部元数据接口返回该字段；`kcloude-auth` 的 Project NetworkPolicy 协调按集群设置决定是否创建 Rancher 管理的默认策略。
- `enableNetworkPolicy=false` 时删除命名空间中带 `cattle.io/creator=norman` 的 Rancher 管理策略（`np-default`/`np-default-allow-all`），保留用户自定义策略；恢复 true 时重新创建；集群元数据缺失时保持既有默认行为。
- 单测：`TestApplyProjectNetworkPolicyDisabledDeletesOnlyRancherManagedPolicies`、`TestClusterNetworkPolicyEnabledReadsClusterMetadata`；本地运行时在 Docker Desktop 切换 `docker-desktop` 集群开关，`default` 命名空间 `np-default` 42 秒内删除，恢复 true 后 60 秒内重建。
- P8 前端供给集群创建/编辑表单已暴露 `enableNetworkPolicy` 开关；无头浏览器页面加载 smoke 通过。

## 验收环境处理

- 本地验收期间临时调整的 `system_settings.mfa=false` 已通过系统设置接口恢复为 `true`；`agent-tls-mode` 保持 `strict`。
- 临时用户/绑定、云凭据、托管集群、Kontainer 驱动、`cluster_clusters`/`cluster_ops` 中的 `p9-*` 测试数据已清理（计数为 0）；内置 `aks`/`eks`/`gke` 驱动保持 active。
- 模拟云进程已停止，临时验收脚本与模拟云脚本已删除；验收期间未打印或写入管理员密码、登录 Token、云凭据明文。

## 未完成与未验收

见 `docs/PENDING_ACCEPTANCE.md`「P9 未完成与未验收项」：真实 AKS/EKS/GKE 云 API 与凭据、真实云端 kubeconfig 可用性与资源同步、真实云删除/导入/升级回滚、高级配置字段真实生效与真实驱动元数据源、P9 前端浏览器验收、M06/M08 operator 方案、M05 命令式 API 扩展与配置字段全集、多实例控制器协调。

## 2026-12-30 本地收尾与运行时验收补充

- **M06/M08 决策**：按 Q7 采用自研 provisioning 控制器，不安装 Rancher operator chart 与 `aks/eks/gke.cattle.io` CRD；operator 权限下发与生命周期 not-applicable，由控制器直接解密云凭据并协调云 API 等价覆盖。
- **多实例协调**：托管集群 operation 增加数据库原子 claim/release 与 worker 标识，避免多副本重复执行 create/update/delete；单测与本地单实例运行时通过，双实例运行时与 leader 选主仍待验收。
- **P9 前端浏览器验收（本地 mock 云）**：启动本地 mock Azure AKS API，设置 `AKS_API_BASE_URL`/`AZURE_AUTH_BASE_URL` 后，浏览器走通云凭据创建/删除、托管集群创建、刷新、更新版本与节点池、仅移出平台（保留云端）、导入已有集群、删除云端集群；修复前端更新表单 `nodePools` 误用 `parseJSONObject` 导致数组解析失败的问题（改用 `parseJSONArray`）。验证完成后已停止 mock 进程、恢复标准环境、删除临时凭据/集群。
- **驱动管理浏览器验收**：浏览器创建动态驱动（记录下载失败 `lastError`）、删除动态驱动、内置 EKS 驱动停用/启用切换通过。
- **剩余真实环境项**：真实 AKS/EKS/GKE 凭据/端点/kubeconfig 可用性/升级回滚/高级配置生效与真实 kontainer-driver 元数据源仍见 `docs/PENDING_ACCEPTANCE.md`。
