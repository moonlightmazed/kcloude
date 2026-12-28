# Kcloude × Rancher v2.11.0：P4b 执行级计划（2026-12-28）

> 上级计划：`docs/superpowers/plans/2026-12-27-remaining-execution-plan.md` §4（v2.1）与 `/Users/atap/Code/project/web/计划.md`。
> 基线：Rancher tag `v2.11.0`（`4b8ab8c`）；Fleet `v0.12.0`（rancher-charts release-v2.11 实际安装 0.12.21）；Helm SDK `v3.22.2`；Kcloude 分支 `rancher-v2.11-alignment`，HEAD `2b693d3`。
> 状态：**待用户确认，尚未修改业务代码**。本文件把 remaining plan §4 落到接口级；与 §4 不一致或 §4 没写到的地方在 §0.1 单列，确认后再实现。
> 约定：错误码沿用 remaining plan §0.2；异步动作沿用 §0.3（写意图 + generation/状态字段，禁止进程内 map 作为任务状态）；所有写动作审计；下游 K8s 操作以调用者身份 impersonation（后台系统任务除外，限定范围并审计）。

---

## 0. 开工前结论与待确认事项

### 0.1 计划与当前代码 / Rancher 源码的差异

| # | remaining plan §4 写法 | 当前代码 / Rancher 源码事实 | 本计划建议 |
| --- | --- | --- | --- |
| 1 | 4.2「调内部 rollback，`revision` = 发布单记录的 revision」 | `delivery_releases.revision` 是用户填写的版本字符串（如 `v1.0.0`），不是 Deployment 的整数 revision；`releaseBeforeCreate` 直接改镜像 | 发布单新增整数字段 `deploymentRevision`：创建时镜像更新后读取 Deployment 注解 `deployment.kubernetes.io/revision` 写入；回滚用该整数。旧记录缺该字段时回退调用内部 image 接口按发布单 `image` 回滚（保留现有行为），`image` 也为空则 400 |
| 2 | 4.3「`metrics` 策略字段与 `evaluatedAt/current/status/lastScale*` 不再读写」 | 集群同步目前写 `current/status/metric` 供列表展示；`metrics` 是旧的阈值策略结构 | `metrics` 改为完整 `autoscaling/v2` `metrics[]`；新增 `behavior`；`current/status/metric` 保留为**只读同步字段**；删除 `evaluatedAt/lastScale*` 的读写与前端展示；创建/更新不再要求 `current`，至少一个 metric 否则 400 |
| 3 | 4.4 `imageSyncInterval` | Fleet v0.12.0 `GitRepoSpec` 的 JSON 字段是 `imageScanInterval`（Go 字段名 `ImageSyncInterval`） | 按 CRD 使用 `imageScanInterval`；`imageSyncInterval` 作为未知字段 400 |
| 4 | 4.4「Helm / Kustomize 选项按 path 或 target 放在 `BundleDeploymentOptions`（`helm{…}`、`kustomize.dir`）→ CR」 | Fleet v0.12.0 `GitRepoSpec`/`GitTarget` 没有 `helm`/`kustomize` 字段；这些选项来自仓库内 `fleet.yaml` 或 Bundle/BundleTarget；Kcloude 没有 Bundle 创建接口 | GitRepo API 不接受 `helm`/`kustomize`，未知字段 400；文档说明在仓库内用 `fleet.yaml` 配置。若需要 Kcloude 扩展，另立需求 |
| 5 | 4.4 Agent-only 集群经隧道创建 SA + TokenRequest 组装 kubeconfig | Agent 注册/心跳目前只上报 `agentVersion/kubernetesVersion/nodeCount/capabilities`，不上报 API Server URL/CA；`FetchClusterKubeconfig` 对 Agent-only 集群 404 | 扩展 `kcloude-agent` 上报 `apiServerURL`、`caData`（base64）；cluster 服务存到集群记录；Fleet 用它们组装 kubeconfig。Agent 未上报时返回 412 并说明 |
| 6 | 4.4 改 workspace 受 Feature `provisioningv2-fleet-workspace-back-population` 控制 | P7 才建 `system_features` 表/Feature Flag 模型 | P4b 先读 `system_settings` 键 `provisioningv2-fleet-workspace-back-population`（缺省 false，false 时 400）；P7 迁移到 Feature Flag。若希望现在建最小 `system_features` 表，请确认 |
| 7 | 4.4「注解 `provisioning.cattle.io/fleet-workspace-name` 优先于记录字段」 | `cluster_clusters.data` 目前没有 `annotations` 字段 | 集群记录新增 `annotations` map；Feature 开启且注解非空时优先；改 workspace 时同步更新记录字段与已有注解 |
| 8 | 4.5 `POST /api/workload/helm-apps/:id/install`、`upgrade` | install 时还没有 app id；现有安装入口是 `POST /api/workload/helm-operations`（action=install），升级是 `POST /api/workload/helm-apps/:id/upgrade` | 保持现有入口，扩展请求体支持 Rancher 风格 `charts[]` + 选项；不新增无意义的 `:id/install`。如需额外别名可加 `POST /api/workload/helm-apps/install`，请确认 |
| 9 | 4.5「给出 `projectId` 则写注解，随后等待 Project 条件 `InitialRolesPopulated`」 | workload 不能直接读 auth 表；`security_project_namespaces` 目前只对内置 Project 从命名空间注解 reconcile，自定义 Project 的 Helm 新建 Namespace 不会自动绑定 | auth 新增内部接口 `GET /internal/projects/:id` 与 `POST /internal/projects/:id/namespaces/bind`；workload 调用绑定并轮询条件，最多 30 秒 |
| 10 | 4.6「fleet 服务 `ClusterCleanup` 钩子（挂在 `fleet-settings` 之外的集群级占位资源上）」「沿用 P2 的 `security_rbac_cleanup_tasks` 模式」 | fleet 目前只有全局 `fleet_settings` 资源，没有集群级占位资源，也没有待清理任务表 | `crud.Resource` 新增 `InternalOnly`（跳过建表/路由，仅参与 cleanup）；fleet 新增占位资源 + `fleet_cleanup_tasks` 表 + reconcile 循环 |
| 11 | 4.5 启动 seed「默认 `https://git.rancher.io/rancher-charts`、`.../rancher-partner-charts`」 | Rancher `pkg/data/dashboard/repo.go`：`defaultURL = "https://git.rancher.io/"`，URL = `defaultURL + strings.TrimPrefix(repoName, "rancher-")`，即 `https://git.rancher.io/charts`、`https://git.rancher.io/partner-charts` | 按 Rancher 源码实现；设置键 `chart-default-url` 默认 `https://git.rancher.io/`，`chart-default-branch` 默认 `release-v2.11`；`partner-chart-default-url` 默认同根，分支 `main` |
| 12 | 4.5 upgrade 选项（Rancher API 没有 `reuseValues`） | 现有 `performHelmUpgrade` 在未传 values 时设置 `ReuseValues=true`（复用上一版本用户 values） | 按 Rancher/Helm 默认：不隐式复用；`resetValues=true` 重置为 Chart 默认值；未传 values 时使用 Chart 默认值。前端文案同步修改。若希望保留 Kcloude 现有「留空复用」行为，请确认 |
| 13 | 4.1「删除内置规则中的 `gitops`；保留 Fleet API 组的 `gitrepos` 规则」 | `builtin.go` 没有字面 `gitops`，但 `projectResources` 与 `project-member` 仍含 `gitrepos`（旧 GitOps 残留）；Fleet 的 `gitrepos` 规则在 `fleetworkspace-*` 中 | 删除 `projectResources`/`project-member` 中的 `gitrepos`；保留 `fleetworkspace-*` 的 `fleet.cattle.io/gitrepos` 规则 |
| 14 | 4.4 管理集群自身强制归属 `fleet-local` | Fleet bootstrap 会自动创建 `fleet-local/local`；现有 `registerFleetCluster` 拒绝手工绑定 `fleet-local` 和管理集群 | 管理集群记录 `fleetWorkspaceName=fleet-local`；自动注册遇到管理集群返回 `skipped=true`（由 bootstrap 管理），状态记为 `Registered`；手工注册仍拒绝 `fleet-local` |
| 15 | 4.4 TokenRequest 周期续期 | 现有 Fleet 注册只对 kubeconfig 模式可用；没有 TokenRequest/续期代码 | 新增 `FLEET_TARGET_TOKEN_TTL`（默认 `1h`）、`FLEET_TARGET_TOKEN_RENEW_BEFORE`（默认 `20m`）、`FLEET_TARGET_TOKEN_RENEW_INTERVAL`（默认 `1m`）；验收时用 `10m/9m/30s` 观察一次续期 |
| 16 | 4.5 仓库刷新失败 | 现有 `refreshCatalogRepo` 失败时清空 `charts` 并把 `status` 设为 `Error` | 失败时保留已有缓存 charts（Rancher 保留 index），写 `conditions`（`Downloaded`/`OCIDownloaded=False`）、`numberOfRetries`、`nextRetryAt`；安装向导按 `enabled !== false && charts.length > 0` 展示；无缓存时仍报错 |
| 17 | 4.5 `serviceAccount` | Rancher `RepoSpec` 还有 `serviceAccountNamespace`；Kcloude Helm 操作在进程内执行，不使用操作 Pod | 保存 `serviceAccount`/`serviceAccountNamespace` 供 API 对齐与展示，不影响进程内 Helm 执行；文档注明 |
| 18 | 4.4 旧字段 `correctDriftEnabled`、`forceSyncGeneration` | 现有前端/接口使用 `correctDriftEnabled`；`forceSyncGeneration` 是 Fleet spec 字段但应由 sync 动作维护 | 拒绝 `correctDriftEnabled`（前端改传 `correctDrift{enabled,...}`）；拒绝用户设置 `forceSyncGeneration`（400，提示用 sync 动作） |
| 19 | 4.4 `caBundle` / 凭据 | Fleet `caBundle` 是 `[]byte`（JSON base64）；现有 GitRepo 凭据由 `username/password/sshPrivateKey/knownHosts` 创建 Secret | `caBundle` 接受 base64 或 PEM（PEM 自动 base64）；`clientSecretName`/`helmSecretName`/`helmSecretNameForPaths`/`ociRegistry.authSecretName` 校验 Secret 存在；`username/password/sshPrivateKey/knownHosts` 继续作为写专用便利字段 |
| 20 | 4.5 `helm-apps` Project 视图 | `crud.Resource` 只有 `ExternalList`，没有额外 WHERE 钩子；`projectId` 不是 helm-apps 字段 | `crud.Resource` 新增 `ListWhere` 钩子（接收请求上下文与 ListQuery），helm-apps 用它按 auth 返回的 Project 命名空间过滤；无效 projectId 返回 400 |

### 0.2 环境新增项（需确认）

| 项 | 用途 | 说明 |
| --- | --- | --- |
| OrbStack 安装 metrics-server | HPA CPU 利用率验收（`metrics.k8s.io`） | 当前 OrbStack 无 metrics-server；P5 的 prometheus-adapter 只提供 `custom.metrics.k8s.io`。安装后保留还是验收后卸载，请确认 |
| 新建第二个 OrbStack 临时集群 | Fleet 双集群注册、`clusterSelector` 同时部署、删除清理验收 | `计划.md` §13 已获准；验收后删除 |
| 在 OrbStack 安装 Fleet | Fleet 验收 | 通过 Kcloude `fleet-settings` 的 install 动作安装 `fleet-crd` + `fleet`；验收后保留还是卸载，请确认 |
| 验收用环境变量 | Agent-only TokenRequest 续期观察 | 临时给 fleet 服务设置 `FLEET_TARGET_TOKEN_TTL=10m`、`FLEET_TARGET_TOKEN_RENEW_BEFORE=9m`、`FLEET_TARGET_TOKEN_RENEW_INTERVAL=30s`，观察一次续期后恢复默认 |

### 0.3 验收边界

- 不修改 `backend/deploy/mysql/init/01_schema.sql` 手写；只改 `gen-seed.mjs` 后重新生成。
- 旧数据不迁移：`delivery_gitops_apps` 直接废弃，文档给出手工 `DROP`；`delivery_releases` 旧记录按「不迁移、直接废弃」清空。
- 不删除或弱化现有测试；新增 Go 单测覆盖权限拒绝、参数校验、状态迁移、依赖失败。
- 前端只调用已实现接口；未验收能力在界面标注。
- 不跨服务直接写别人的表；跨服务走内部 HTTP + 内部令牌。

---

## 1. 4.1 自有 GitOps 下线（G04）

### 1.1 后端与数据

| 项 | 处置 |
| --- | --- |
| 删除文件 | `kcloude-delivery/cmd/server/gitops.go`、`gitops_loop.go`、`gitops_test.go` |
| `kcloude-delivery/cmd/server/main.go` | 删除 `gitops-apps` 资源定义；删除 `startGitOpsAutoSync(conn)` 调用；保留 `releases` 资源、`migrateReleaseIdentity`、`startReleaseReconcileLoop` |
| `kcloude-delivery/cmd/server/k8s.go` | 保留 `fieldText`、`releaseScope`、`releaseRevision`、`releaseValidateCreate`、`releaseBeforeCreate`、`releaseRollbackAction`、`releasePauseAction`、`releaseLogsAction`；4.2 改造这些函数；当前文件没有 gitops 专用函数，无需额外删除 |
| 种子 | `backend/deploy/scripts/gen-seed.mjs` 的 `TABLES` 与 `IDENTITY_FIELDS` 删除 `delivery_gitops_apps`；运行 `node backend/deploy/scripts/gen-seed.mjs` 重新生成 `01_schema.sql` |
| 已有库 | 执行 `backend/deploy/mysql/migrations/20261228_p4b.sql`（新增 `fleet_cleanup_tasks`、`DROP TABLE IF EXISTS delivery_gitops_apps;`）；fleet 启动也会幂等补建 `fleet_cleanup_tasks` |
| 残留引用 | `kcloude-common/crud/yaml.go` 删除 `delivery/gitops-apps` 映射；`kcloude-common/crud/crud.go` 的 `resourceNamespaced` 删除 `gitops-apps`；`kcloude-cluster/cmd/server/main.go` 的 `invalidateResourceCache` 删除 `delivery_gitops_apps` |

### 1.2 RBAC / 网关 / 前端

| 项 | 处置 |
| --- | --- |
| `kcloude-auth/internal/rbac/permission.go` | 删除 `resourceAlias["gitops-apps"]`；保留 `knownAPIModules["delivery"]`、`resourceScope` 的 delivery 分支 |
| `kcloude-auth/internal/rbac/builtin.go` | 删除 `projectResources` 与 `project-member` 中的 `gitrepos`（旧 GitOps 残留）；保留 `fleetworkspace-admin/member/readonly` 的 `fleet.cattle.io/gitrepos` 规则 |
| `kcloude-gateway/cmd/server/authorize.go` | `developerWritePrefixes` 去掉 `/api/delivery/`；保留 `modulePermissionAliases["delivery"]` 与 `isClusterScopedPath` 的 delivery 分支 |
| 前端 | `kcloude-web/src/pages/delivery.jsx` 删除 `GitOps` 组件与 `fetchGitOps`；`App.jsx` 删除 `/delivery/gitops` 路由与 `GitOps` 导入；`menu.jsx` 删除「Kcloude GitOps（自有）」菜单；保留 Releases 页面 |

### 1.3 标准与验收

- `grep -ri "gitops" kcloude-*/ kcloude-web/src backend/deploy` 只剩 Fleet 相关或文档。
- `POST /api/delivery/gitops-apps` 返回 404；`GET /api/delivery/gitops-apps` 返回 404。
- Fleet 页面可用且不受影响；`bash scripts/build-all.sh`、`bash scripts/test-all.sh`、`cd kcloude-web && npm run build` 通过。

---

## 2. 4.2 发布管理改用工作负载接口（G05）

### 2.1 工作负载内部接口

#### 2.1.1 `POST /internal/workload/deployments/:cluster/:ns/:name/rollback`

| 字段 | 内容 |
| --- | --- |
| 路径 | `POST /internal/workload/deployments/:cluster/:ns/:name/rollback` |
| 权限 | 内部令牌 + 调用者签名身份；调用者需在该命名空间有 `workloads-manage`（服务内调 auth `/internal/rbac/authorize` 二次校验） |
| 请求 / 响应 | 请求 `{revision: int, container?: string}`；响应 `{revision: int, image: string, updatedAt: string}` |
| 逻辑 | ①校验 cluster/ns/name、revision ≥ 1；②以调用者身份读取 Deployment；③列出归属该 Deployment 的 ReplicaSet，按 `deployment.kubernetes.io/revision` 找到目标 revision；不存在返回 404；④把目标 ReplicaSet 的 `spec.template` 深拷贝写回 Deployment 并 Update（等价 `kubectl rollout undo --to-revision`）；⑤读取更新后的 Deployment，返回新的 `deployment.kubernetes.io/revision`、目标容器镜像（`container` 指定时取该容器，否则第一个容器）与更新时间；⑥审计成功/失败 |
| 标准 | K8s 中生成新 revision，且新模板等于目标 revision；不写 MySQL 假状态；无权限 403；revision 不存在 404 |
| 边界 | 不修改 Deployment 的 `spec.paused`；`container` 仅用于选择返回镜像，不改变「整模板回写」语义；目标 ReplicaSet 不存在时 404 |
| 依据 | remaining plan §4.2；`kubectl rollout undo --to-revision` 语义 |
| 验收 | 单测 + OrbStack 真实验收（发布单回滚后 Deployment 模板与 revision 变化） |

#### 2.1.2 `POST /internal/workload/deployments/:cluster/:ns/:name/pause`

| 字段 | 内容 |
| --- | --- |
| 路径 | `POST /internal/workload/deployments/:cluster/:ns/:name/pause` |
| 权限 | 内部令牌 + 调用者签名身份；调用者需在该命名空间有 `workloads-manage` |
| 请求 / 响应 | 请求 `{paused: bool}`；响应 `{paused: bool}` |
| 逻辑 | ①校验参数；②以调用者身份读取 Deployment；③设置 `spec.paused = paused` 并 Update；④返回实际值；⑤审计 |
| 标准 | `kubectl get deploy -o jsonpath='{.spec.paused}'` 与请求一致；重复设置幂等；暂停期间控制器不滚动 |
| 边界 | 不修改镜像、副本数、模板；Deployment 不存在 404 |
| 依据 | remaining plan §4.2；E01 暂停/恢复 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 2.1.3 `POST /internal/workload/deployments/:cluster/:ns/:name/image`

| 字段 | 内容 |
| --- | --- |
| 路径 | `POST /internal/workload/deployments/:cluster/:ns/:name/image` |
| 权限 | 内部令牌 + 调用者签名身份；调用者需在该命名空间有 `workloads-manage` |
| 请求 / 响应 | 请求 `{image: string, container?: string}`；响应 `{image: string, revision: int, updatedAt: string}` |
| 逻辑 | ①校验 image 非空；②读取 Deployment；③按 `container` 查找容器（缺省第一个），不存在 404；④更新镜像并 Update；⑤返回镜像、新 revision、更新时间；⑥审计 |
| 标准 | 镜像真实写入；新 revision 生成；不写 MySQL 假状态 |
| 边界 | 不改变其他容器、副本数、模板其他字段；Deployment 不存在 404 |
| 依据 | remaining plan §4.2；替代 `releaseBeforeCreate` 直接改镜像 |
| 验收 | 单测 + OrbStack 真实验收 |

### 2.2 对外接口（发布单与 Deployment 动作）

#### 2.2.1 `POST /api/delivery/releases`（改造内部实现）

| 字段 | 内容 |
| --- | --- |
| 路径 | `POST /api/delivery/releases`（对外不变） |
| 权限 | `releases create`，Project 作用域（网关 RBAC）；服务内校验调用者对目标集群/命名空间的 `workloads-manage` |
| 请求 / 响应 | 请求同现有（`app/name`、`namespace`、`cluster`、`image`、`revision` 字符串等）；响应发布记录，新增 `deploymentRevision` 整数 |
| 逻辑 | ①校验应用、镜像、版本唯一性；②以调用者签名身份调内部 image 接口更新 Deployment；③把内部接口返回的 `revision` 写入 `deploymentRevision`；④写 `status=发布中`、`progress=0%`、`operator`、`time`；⑤审计；⑥失败返回 5xx 且不写记录 |
| 标准 | Deployment 镜像真实更新；`deploymentRevision` 与 K8s 注解一致；失败不落库 |
| 边界 | 旧记录无 `deploymentRevision` 时回滚走 2.2.2 的回退逻辑；`revision` 字符串仍作为发布版本号与唯一键 |
| 依据 | remaining plan §4.2；`kcloude-delivery/cmd/server/k8s.go` |
| 验收 | 单测 + OrbStack 真实验收 |

#### 2.2.2 `POST /api/delivery/releases/:id/rollback`

| 字段 | 内容 |
| --- | --- |
| 路径 | `POST /api/delivery/releases/:id/rollback`（对外不变） |
| 权限 | `releases update`，Project 作用域；服务内校验 `workloads-manage` |
| 请求 / 响应 | 请求无 body；响应发布记录（`status=已回滚到此版本`、`rollbackAt`、`rollbackBy`） |
| 逻辑 | ①校验调用者对目标集群/命名空间的 `workloads-manage`；②若记录有 `deploymentRevision`，调内部 rollback 接口；否则若 `image` 非空，调内部 image 接口按发布单镜像回滚；两者都没有返回 400；③成功后把同应用其他「已发布/发布中/已暂停」记录标为「已被回滚」；④写 `rollbackAt/rollbackBy`、`status=已回滚到此版本`、`progress=0%`、删除 `finishedAt`；⑤审计；⑥失败返回 5xx 且**不写** `rollbackAt` |
| 标准 | K8s Deployment 真实回滚；失败不写回滚时间；台账状态由只读同步推进 |
| 边界 | 不直接操作 K8s；不调用 Helm；旧记录回退 image 时在响应/审计中注明 |
| 依据 | remaining plan §4.2；`releaseRollbackAction` |
| 验收 | 单测 + OrbStack 真实验收 |

#### 2.2.3 `POST /api/delivery/releases/:id/pause`

| 字段 | 内容 |
| --- | --- |
| 路径 | `POST /api/delivery/releases/:id/pause`（对外不变） |
| 权限 | `releases update`，Project 作用域；服务内校验 `workloads-manage` |
| 请求 / 响应 | 请求 `{paused: bool}`（必填）；响应发布记录 + `message` |
| 逻辑 | ①校验状态为「发布中/已暂停」；②校验 `paused` 为布尔；③调内部 pause 接口；④按返回设置 `status=已暂停/发布中`、`pausedAt`；⑤审计；⑥失败不写 `pausedAt` |
| 标准 | Deployment `spec.paused` 与请求一致；重复设置幂等 |
| 边界 | 不再使用「翻转」语义；缺少 `paused` 返回 400；前端同步改为显式传值 |
| 依据 | remaining plan §4.2；`releasePauseAction` |
| 验收 | 单测 + OrbStack 真实验收 |

#### 2.2.4 工作负载对外 Deployment 动作（E01 提前）

| 路径 | 权限 | 请求 / 响应 | 逻辑 / 标准 | 边界 |
| --- | --- | --- | --- | --- |
| `POST /api/workload/deployments/:id/rollback` | `deployments update`，Project 作用域 | `{revision?: int, container?: string}` → 更新后的 Deployment 记录 | 有 `revision` 调内部 rollback 逻辑；缺省回滚到上一版（现有行为）；返回新 revision | revision 不存在 404；无权限 403 |
| `POST /api/workload/deployments/:id/pause` | 同上 | `{paused: bool}` → 更新后的记录 | 调内部 pause 逻辑；`paused` 缺省 true | 非布尔 400 |
| `POST /api/workload/deployments/:id/resume` | 同上 | 无 body → 更新后的记录 | 调内部 pause `{paused:false}` | — |
| `POST /api/workload/deployments/:id/image` | 同上 | `{image, container?}` → 更新后的记录 | 现有动作保留，复用内部 image 逻辑 | 镜像为空 400 |

### 2.3 标准与验收

- 发布单回滚/暂停后 K8s Deployment 真实变化；台账状态由 `release_loop.go` 只读同步得出。
- 内部接口无内部令牌 401；调用者无 `workloads-manage` 403；下游 RBAC 拒绝时返回 403/5xx 且不写假状态。
- 审计记录操作者、资源、集群、结果、原因。
- 单测覆盖：权限拒绝、参数校验、revision 不存在、依赖失败、旧记录回退。

---

## 3. 4.3 HPA 本地评估下线与原生 HPA 补齐（F13）

### 3.1 删除项

| 项 | 处置 |
| --- | --- |
| 后端 | 删除 `evaluate` 动作、`evaluateHPA`、`evaluateAllHPAs`、`hpaAutoEvaluateLoop`、`collectHPAMetric`、`applyHPAScale`、`HPA_EVAL_INTERVAL` 读取；删除 `hpaAutoEvaluateLoop` 启动调用 |
| 字段 | 不再读写 `evaluatedAt`、`lastScaleAt`、`lastScaleBy`、`lastScaleReason`、`lastScaleFrom`、`lastScaleTo`；`metrics` 改为完整 v2 数组；新增 `behavior` |
| 保留 | `config_hpas` 表（原生 HPA 同步 + CRUD，一表两用）；Agent HPA informer；`current/status/metric` 作为只读同步展示字段 |
| 环境变量 | `.env.example`、`backend/README.md` 删除 `HPA_EVAL_INTERVAL` |
| 前端 | `config.jsx` 删除「立即评估」按钮、创建/更新后自动评估、本地阈值策略表单与「每 30 秒自动评估」文案；改为原生 HPA 表单 |

### 3.2 接口：`POST/PUT /api/config/hpas`（改造）

| 字段 | 内容 |
| --- | --- |
| 路径 | `POST /api/config/hpas`、`PUT /api/config/hpas/:id`（现有） |
| 权限 | `horizontalpodautoscalers create/update`，Project 作用域 |
| 请求 / 响应 | 请求：`name`、`namespace`、`cluster`、`target`（`Kind/Name`）、`min`、`max`、`metrics[]`（完整 `autoscaling/v2` MetricSpec）、`behavior`（完整 `autoscaling/v2` HorizontalPodAutoscalerBehavior）；`current` 可选（只读展示，创建/更新不要求）。响应：保存后的记录，含 `metrics`、`behavior`、`current`、`status`、`metric` |
| 逻辑 | ①校验 `min>=1`、`max>=min`、`target` 格式、目标 Deployment 存在（若集群可达）；②校验 `metrics` 至少一项；③按类型校验：`Resource` 需 `resource.name` + `target.type`（Utilization 需 `averageUtilization` 1~100；Value/AverageValue 需合法 quantity）；`ContainerResource` 另需 `container`；`Pods` 需 `metric.name` + `target` quantity；`Object` 需 `describedObject.kind/name` + `metric.name` + `target` quantity；`External` 需 `metric.name` + `target` quantity；未知类型 400；④校验 `behavior`：`scaleUp/scaleDown.stabilizationWindowSeconds >= 0`、`policies[]` 的 `type` 为 `Pods/Percent`、`value > 0`、`periodSeconds > 0`、`selectPolicy` 为 `Max/Min/Disabled`；⑤把 `metrics`/`behavior` JSON 反序列化为 `autoscalingv2` 类型，构造/更新原生 HPA（`ScaleTargetRef`、`MinReplicas`、`MaxReplicas`、`Metrics`、`Behavior`）；⑥读取更新后的 HPA，回填 `current`、`status`、`metric` 摘要；⑦审计 |
| 标准 | `kubectl get hpa -o yaml` 与平台记录一致；平台不再写任何 Deployment 的 `spec.replicas`；无 metrics 的创建请求 400；K8s 为最终校验边界（K8s 拒绝时返回 400/422 并带原因） |
| 边界 | 只接受 `autoscaling/v2`；不提供旧阈值策略兼容；`current/status/metric` 只读，客户端传入被忽略或覆盖；删除 HPA 仍走现有 `deleteKubeHPA` |
| 依据 | remaining plan §4.3；`autoscaling/v2` API；`kcloude-config/cmd/server/k8s.go` |
| 验收 | 单测 + OrbStack 真实验收（CPU 利用率 + 自定义指标） |

### 3.3 集群同步改造

- `kcloude-cluster/cmd/server/main.go` 的 `kubeHPA` 扩展：`Spec.Metrics []map[string]any`、`Spec.Behavior map[string]any`、`Status.CurrentReplicas/DesiredReplicas/LastScaleTime`、`Status.Conditions`。
- 同步行写入：`name/namespace/cluster/target/min/max/current/status/metric/metrics/behavior`；`metric` 摘要支持 `Resource/ContainerResource/Pods/Object/External`；`behavior` 无值时写 `nil` 以清除旧值；不再写 `evaluatedAt/lastScale*`。
- `syncTable` 合并逻辑保留用户字段（如 `description`），同步字段覆盖；HPA 删除时由现有同步删除逻辑处理。

### 3.4 前端改造（`config.jsx`）

- 列表：展示 `target`、`min/max/current`、指标摘要、`status`、`behavior` 摘要；删除评估时间/最后扩缩时间列。
- 表单：`metrics` 支持添加/删除多条，类型选择 `Resource/ContainerResource/Pods/Object/External`，按类型显示字段；`behavior` 提供 JSON 文本域（校验 JSON 对象）或结构化 `scaleUp/scaleDown` 编辑；创建/更新后不再调用 evaluate。
- 文案改为「由 Kubernetes HPA 控制器评估，平台只维护 spec」。

### 3.5 验收

- OrbStack 安装 metrics-server 后创建 CPU 利用率 HPA；再创建带 `custom.metrics.k8s.io` 自定义指标的 HPA；`kubectl get hpa -o yaml` 与平台记录一致。
- 平台不再写 Deployment `spec.replicas`；无 metrics 创建 400；旧 `evaluate` 路由 404。

---

## 4. 4.4 Fleet 补齐（G03、G09）

### 4.1 数据与配置变更

| 项 | 内容 |
| --- | --- |
| `cluster_clusters.data` 新增 | `fleetWorkspaceName`（默认取设置 `fleet-default-workspace-name`，缺省 `fleet-default`；管理集群 `fleet-local`）、`fleetRegistrationStatus`（`Pending/Registered/Failed`）、`fleetRegistrationError`、`fleetRegisteredAt`、`fleetClusterName`、`annotations`（map，支持 `provisioning.cattle.io/fleet-workspace-name`）、`caData`（Agent 上报的 CA，base64） |
| 新表 | `fleet_cleanup_tasks`：`name` 唯一、`cluster`、`clusterId`、`workspace`、`fleetCluster`、`secretName`、`status`（`Pending/Done/Failed`）、`attempts`、`lastError`、`createdAt`、`updatedAt`；加入 `gen-seed.mjs` 并重新生成 `01_schema.sql` |
| 设置键 | `fleet-default-workspace-name`（默认 `fleet-default`）、`provisioningv2-fleet-workspace-back-population`（默认 false）；P4b 通过 system `/internal/settings` 读取，缺省用默认值；P7 迁移到 Feature Flag |
| 环境变量 | 新增 `FLEET_TARGET_TOKEN_TTL`（默认 `1h`）、`FLEET_TARGET_TOKEN_RENEW_BEFORE`（默认 `20m`）、`FLEET_TARGET_TOKEN_RENEW_INTERVAL`（默认 `1m`）；`.env.example`/README 同步 |
| Agent | `kcloude-agent` 上报 `apiServerURL`、`caData`（base64）；cluster 服务 `agentConnectionInfo`、`markAgentConnected`、`markAgentHeartbeat` 保存到集群记录 |

### 4.2 GitRepo 接口

#### 4.2.1 `POST /api/fleet/git-repos`、`PUT /api/fleet/git-repos/:namespace/:name`

| 字段 | 内容 |
| --- | --- |
| 路径 | `POST /api/fleet/git-repos`；`PUT /api/fleet/git-repos/:namespace/:name` |
| 权限 | Workspace 内 `gitrepos create/update`（网关 RBAC + Fleet 服务 impersonation） |
| 请求 / 响应 | 请求字段对齐 Fleet v0.12.0 `GitRepoSpec`：`repo`、`branch`、`revision`、`paths[]`、`targets[]`（`name/clusterName/clusterSelector/clusterGroup/clusterGroupSelector`）、`clientSecretName`、`helmSecretName`、`helmSecretNameForPaths`、`helmRepoURLRegex`、`caBundle`、`insecureSkipTLSVerify`、`paused`、`disablePolling`、`pollingInterval`、`serviceAccount`、`targetNamespace`、`keepResources`、`deleteNamespace`、`correctDrift{enabled,force,keepFailHistory}`、`imageScanInterval`、`imageScanCommit{authorName,authorEmail,messageTemplate}`、`ociRegistry{reference,authSecretName,basicHTTP,insecureSkipTLS}`；写专用便利字段 `username/password/sshPrivateKey/knownHosts`；`workspace`（创建时 query 或 body）、`name`（创建）。响应：`fleetResourceView("GitRepo", obj)` |
| 逻辑 | ①校验 workspace 存在且为 Kcloude 管理的 Fleet Workspace；②严格校验字段：未知字段 400（含 `helm`、`kustomize`、`imageSyncInterval`、`correctDriftEnabled`、`forceSyncGeneration`）；③校验 `repo` URL、`paths` 不越界、`targets` 至少一个且选择器合法、`pollingInterval`/`imageScanInterval` 为合法 Go duration 且 ≥1s、`helmRepoURLRegex` 可编译、`caBundle` base64/PEM 可解码、布尔字段类型正确；④`correctDrift`/`imageScanCommit`/`ociRegistry` 子字段白名单校验；⑤`clientSecretName`/`helmSecretName`/`helmSecretNameForPaths`/`ociRegistry.authSecretName` 校验 Secret 存在于 workspace；⑥若提供 `username/password/sshPrivateKey`，创建/更新受管 Secret 并设置 `clientSecretName`；⑦映射到 `fleet.cattle.io/v1alpha1 GitRepo` spec（只写 spec 中存在的字段）；⑧创建/更新 CR；失败时清理本次新建的受管 Secret；⑨审计 |
| 标准 | 字段与实际安装的 fleet-crd schema 一致；未知字段 400；`caBundle`/凭据正确落 Secret/spec；更新时未提供字段保留原值，显式空值清除可选字段 |
| 边界 | 不接受 `helm`/`kustomize`（用仓库内 `fleet.yaml`）；不接受用户设置 `forceSyncGeneration`（用 sync 动作）；`targets` 至少一个；`workspace` 不可改（更新路径决定） |
| 依据 | Fleet v0.12.0 `pkg/apis/fleet.cattle.io/v1alpha1/gitrepo_types.go:52-140`；remaining plan §4.4 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 4.2.2 `POST /api/fleet/git-repos/:namespace/:name/pause` / `resume`

| 字段 | 内容 |
| --- | --- |
| 路径 | 现有 pause/resume |
| 权限 | Workspace `gitrepos update` |
| 请求 / 响应 | 无 body；响应 `{message, resource}` |
| 逻辑 | 置 `spec.paused=true/false`；Fleet 由此暂停/恢复 Bundle/BundleDeployment 推进 |
| 标准 | GitRepo 状态不再推进 / 恢复；审计 |
| 边界 | 不修改其他 spec 字段 |
| 依据 | remaining plan §4.4；Fleet `GitRepoSpec.Paused` |
| 验收 | 单测 + OrbStack 真实验收（暂停期间推 Git 不生效，恢复后生效） |

#### 4.2.3 `POST /api/fleet/git-repos/:namespace/:name/sync`

| 字段 | 内容 |
| --- | --- |
| 路径 | 现有 sync |
| 权限 | Workspace `gitrepos update` |
| 请求 / 响应 | 无 body；响应 `{message, resource}` |
| 逻辑 | 递增 `spec.forceSyncGeneration`（spec 字段，不是注解）；Fleet 发现 spec ≠ `status.updateGeneration` 时新建 GitJob 并删除旧 GitJob |
| 标准 | 立即重新拉取并部署到全部目标；重复点击只多一次同步；审计 |
| 边界 | 不写 `fleet.cattle.io/force-sync-generation` 注解（那是 GitJob 标签） |
| 依据 | remaining plan §4.4；Fleet `GitRepoSpec.ForceSyncGeneration` |
| 验收 | 单测 + OrbStack 真实验收 |

#### 4.2.4 `GET /api/fleet/git-repos/:namespace/:name/logs`

| 字段 | 内容 |
| --- | --- |
| 路径 | 新增 `GET /api/fleet/git-repos/:namespace/:name/logs` |
| 权限 | Workspace `gitrepos get` |
| 请求 / 响应 | 无 body；响应 `{name, namespace, job, pod, container, lines[]}` |
| 逻辑 | ①以调用者身份读取 GitRepo（404）；②列出 namespace 内 Job，按名称前缀 `<name>-` 或 ownerReference/label 匹配，取最新 CreationTimestamp；③列出该 Job 的 Pod（`job-name=<job>` 或 ownerReference），取最新；④读取容器 `fleet` 日志；容器不存在时尝试 init 容器 `gitcloner-initializer`；⑤返回日志行；⑥无 Job/Pod 返回 404「未找到 GitJob Pod」；日志读取失败返回 502 |
| 标准 | 与 `kubectl logs` 一致；权限拒绝 403 |
| 边界 | 只读；不创建/删除 Job/Pod；不返回其他 GitRepo 日志 |
| 依据 | Fleet GitJob Job 命名 `<gitrepo>-<5hex>`、容器 `fleet`、init 容器 `gitcloner-initializer`；remaining plan §4.4 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 4.2.5 `GET /api/fleet/git-repos/:namespace/:name/resources`

| 字段 | 内容 |
| --- | --- |
| 路径 | 新增 `GET /api/fleet/git-repos/:namespace/:name/resources` |
| 权限 | Workspace `gitrepos get` |
| 请求 / 响应 | 响应 `{name, namespace, state, message, resources[], resourceCounts}`；`resources[]` 含 `apiVersion, kind, type, id, namespace, name, state, error, transitioning, message, incompleteState, perClusterState{ready,waitApplied,pending,modified,orphaned,missing,unknown,notReady}` |
| 逻辑 | 读取 GitRepo CR；规范化 `status.resources[]` 与 `status.resourceCounts`；`state` 取 `status.display.state`，为空时按 `ErrApplied > WaitApplied > Modified > OutOfSync > Pending > NotReady > Ready` 取最高 |
| 标准 | 与 CR 状态一致；无 resources 返回空数组 |
| 边界 | 只读；不重新计算 Fleet 未提供的状态 |
| 依据 | Fleet `GitRepoStatus.StatusBase.Resources`；remaining plan §4.4 |
| 验收 | 单测 + OrbStack 真实验收 |

### 4.3 BundleDeployment 接口

#### 4.3.1 `POST /api/fleet/bundle-deployments/:namespace/:name/force-sync`

| 字段 | 内容 |
| --- | --- |
| 路径 | 新增 `POST /api/fleet/bundle-deployments/:namespace/:name/force-sync` |
| 权限 | Workspace `bundledeployments update` |
| 请求 / 响应 | 无 body；响应 `{message, resource}` |
| 逻辑 | ①读取 BundleDeployment；②取 `spec.options.forceSyncGeneration`（int64），递增；若新值 ≤0 或等于 `status.syncGeneration` 再递增一次；③merge patch `spec.options.forceSyncGeneration`；④返回更新后的 view；⑤审计 |
| 标准 | 该集群立即重新部署，不影响同仓库其他部署；值 >0 且 ≠ `status.syncGeneration` |
| 边界 | 只改该 BundleDeployment；不修改父 GitRepo/Bundle |
| 依据 | Fleet `BundleDeploymentSpec.Options.ForceSyncGeneration`；remaining plan §4.4（Kcloude 自有便利动作） |
| 验收 | 单测 + OrbStack 真实验收 |

#### 4.3.2 `POST /api/fleet/bundle-deployments/:namespace/:name/correct-drift`

| 字段 | 内容 |
| --- | --- |
| 路径 | 现有 correct-drift（改造） |
| 权限 | Workspace `bundledeployments update` |
| 请求 / 响应 | 请求 `{enabled: bool, force?: bool, keepFailHistory?: bool}`；响应 `{gitRepo: "ns/name", affects: "gitRepo:ns/name", correctDrift: {...}, resource, message}` |
| 逻辑 | ①校验 `enabled` 必填布尔，`force/keepFailHistory` 可选布尔；②读取 BundleDeployment，取标签 `fleet.cattle.io/repo-name` 与 `fleet.cattle.io/bundle-namespace`；缺失返回 400「无法定位父 GitRepo」；③读取父 GitRepo 现有 `spec.correctDrift`，合并本次提供的字段（未提供保留原值）；④patch 父 GitRepo `spec.correctDrift`；⑤响应明确 `affects: gitRepo:<ns>/<name>` 与影响范围提示；⑥审计 |
| 标准 | 修改的是父 GitRepo，不是 BundleDeployment；响应带影响范围；`enabled` 语义：`status.modifiedStatus` 非空时 agent 对当前版本做 Helm rollback 纠偏；`force` 带 `--force`；`keepFailHistory` 保留失败 rollback 版本 |
| 边界 | 父 GitRepo 不存在 404；不再回退 patch BundleDeployment |
| 依据 | Fleet `CorrectDrift`；remaining plan §4.4 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 4.3.3 `GET /api/fleet/bundle-deployments/:namespace/:name/resources`

| 字段 | 内容 |
| --- | --- |
| 路径 | 新增 `GET /api/fleet/bundle-deployments/:namespace/:name/resources` |
| 权限 | Workspace `bundledeployments get` |
| 请求 / 响应 | 响应 `{name, namespace, state, ready, nonModified, syncGeneration, resourceCounts, modifiedStatus[], nonReadyStatus[], resources[]}`；`resources[]` 为 `status.resources` 元数据（kind/apiVersion/namespace/name/createdAt） |
| 逻辑 | 读取 BundleDeployment CR；规范化 `status.modifiedStatus`、`status.nonReadyStatus`、`status.resourceCounts`、`status.resources`、`ready`、`nonModified`、`syncGeneration` |
| 标准 | 与 CR 状态一致；`modifiedStatus` 非空时 `state=OutOfSync` |
| 边界 | 只读；不计算 Fleet 未提供的 diff |
| 依据 | Fleet `BundleDeploymentStatus`；remaining plan §4.4 |
| 验收 | 单测 + OrbStack 真实验收 |

### 4.4 集群注册与 workspace 归属

#### 4.4.1 `POST /api/fleet/clusters`（保留手工，改造）

| 字段 | 内容 |
| --- | --- |
| 路径 | 现有 `POST /api/fleet/clusters` |
| 权限 | Workspace `clusters create` + 目标集群 `cluster-owner`（服务内调 auth `/internal/rbac/authorize`，path `/api/cluster/clusters/1/fleetWorkspace`，cluster=目标集群） |
| 请求 / 响应 | 请求 `{cluster, workspace, name?, agentEnvVars?, agentNamespace?, privateRepoURL?, templateValues?, agentTolerations?, agentAffinity?, agentResources?, hostNetwork?, redeployAgentGeneration?}`；响应 Fleet Cluster view |
| 逻辑 | ①校验 workspace 存在且为受管 Workspace；拒绝 `fleet-local` 与目标=管理集群；②校验 Fleet 已安装（否则 412）；③调 cluster 内部 `GET /internal/clusters/:name` 取 `clusterId/importMode/apiServer/caData`；④跨 workspace 遍历所有 Fleet Cluster，按 `spec.clientID == clusterId` 或标签 `kcloude.io/cluster-id`/`kcloude.io/cluster-name` 去重：已存在（含同 workspace）→ 409；⑤生成 kubeconfig：kubeconfig 模式用 `FetchClusterKubeconfig`；Agent-only 模式经隧道创建 SA `kcloude-fleet-target` + CRB `cluster-admin` + TokenRequest，组装 kubeconfig；⑥创建/更新 Secret（标签 `kcloude.io/managed=true`、`kcloude.io/fleet-target=true`、`kcloude.io/cluster-id`、`kcloude.io/cluster-name`；注解 `kcloude.io/fleet-cluster`、`kcloude.io/fleet-workspace`、Token 过期时间等）；⑦创建 Fleet Cluster CR（标签 `kcloude.io/managed=true`、`kcloude.io/cluster-id`、`kcloude.io/cluster-name`、`kcloude.io/cluster-display-name`；spec `clientID`、`kubeConfigSecret`、`kubeConfigSecretNamespace` + 可选字段）；⑧调 cluster 内部更新 `fleetWorkspaceName/fleetRegistrationStatus/fleetClusterName`；⑨审计 |
| 标准 | 第二次注册同一集群 409；跨 workspace 注册 409；Agent-only 集群可注册；Secret/CR 标签正确 |
| 边界 | 不手工绑定 `fleet-local`；管理集群由 bootstrap 管理；Fleet 未安装 412 |
| 依据 | remaining plan §4.4；Fleet `ClusterSpec`；Rancher `fleetcluster` 控制器 |
| 验收 | 单测 + OrbStack 双集群验收 |

#### 4.4.2 `POST /internal/fleet/register-cluster`（内部）

| 字段 | 内容 |
| --- | --- |
| 路径 | 新增 `POST /internal/fleet/register-cluster` |
| 权限 | 内部令牌；自动注册为系统身份，审计 actor=system |
| 请求 / 响应 | 请求 `{cluster, workspace}`；响应 `{registered: bool, skipped?: bool, workspace, fleetClusterName, resource?}` |
| 逻辑 | ①校验 Fleet 已安装，未安装返回 412；②调 cluster 内部取集群元数据；③若目标=管理集群：返回 `{skipped:true, workspace:"fleet-local", fleetClusterName:"local", registered:true}`；④若 workspace 为空，取集群记录 `fleetWorkspaceName` 或设置默认；⑤按 4.4.1 的去重/凭据/CR 逻辑注册；同 workspace 已存在且 clusterId 相同 → 幂等返回现有；其他 workspace 已存在 → 409；⑥审计 |
| 标准 | Agent 首次连接后自动注册；Fleet 未安装返回 412（不静默）；重复调用幂等 |
| 边界 | 不要求用户身份；不手工绑定 `fleet-local`；不修改集群记录（由调用方更新） |
| 依据 | remaining plan §4.4；Fleet `ClusterSpec` |
| 验收 | 单测 + OrbStack 真实验收 |

#### 4.4.3 自动注册与补注册（无对外接口）

| 项 | 逻辑 |
| --- | --- |
| 触发 | cluster 服务 `agentConnectHandler` 在 `markAgentConnected` 成功后异步调用 `ensureFleetRegistration(clusterName)` |
| 工作区 | 读取集群记录 `fleetWorkspaceName`；为空时读设置 `fleet-default-workspace-name`（缺省 `fleet-default`）并写回；管理集群由 fleet 内部返回 `fleet-local` 后写回 |
| 成功 | 更新 `fleetWorkspaceName/fleetRegistrationStatus=Registered/fleetRegisteredAt/fleetClusterName`，清空错误 |
| 412（Fleet 未安装） | 记录 `fleetRegistrationStatus=Pending`、`fleetRegistrationError`；不阻塞 Agent 连接；后台每 30 秒重试；Fleet 安装成功后 fleet 服务调 cluster 内部 `POST /internal/fleet/retry-pending` 立即重试 |
| 409/400 | 记录 `Failed` + 错误，不自动重试（需人工处理） |
| 5xx/网络 | 记录 `Failed` + 错误，按 30 秒重试（最多保留最近错误） |
| 审计 | 成功/失败都写审计（actor=system 或触发用户） |

#### 4.4.4 集群内部接口（供 Fleet 调用）

| 路径 | 权限 | 请求 / 响应 | 逻辑 / 标准 |
| --- | --- | --- | --- |
| `GET /internal/clusters/:name` | 内部令牌 | → `{name, clusterId, importMode, apiServer, caData, owner, fleetWorkspaceName, fleetRegistrationStatus, annotations}` | 读取集群记录；不存在 404；不返回 kubeconfig/凭据 |
| `POST /internal/clusters/:name/fleet-registration` | 内部令牌 | `{workspace, status, fleetClusterName?, error?}` → 更新后的集群记录摘要 | 更新 `fleetWorkspaceName/fleetRegistrationStatus/fleetRegistrationError/fleetRegisteredAt/fleetClusterName`；状态白名单；审计 |
| `POST /internal/fleet/retry-pending` | 内部令牌 | 无 body → `{triggered: true}` | 异步触发一次待注册集群重试；不阻塞 |

#### 4.4.5 `POST /api/cluster/clusters/:id/fleetWorkspace`

| 字段 | 内容 |
| --- | --- |
| 路径 | 新增 `POST /api/cluster/clusters/:id/fleetWorkspace` |
| 权限 | `clusters update`，Cluster 作用域；服务内校验 `cluster-owner`（auth `/internal/rbac/authorize`，path `/api/cluster/clusters/1/fleetWorkspace`） |
| 请求 / 响应 | 请求 `{workspace: string}`；响应更新后的集群记录摘要 |
| 逻辑 | ①校验 Feature `provisioningv2-fleet-workspace-back-population` 开启（读 system 设置，缺省 false；false → 400 并提示）；②校验 workspace 存在且为受管 Workspace；管理集群只允许 `fleet-local`，非管理集群拒绝 `fleet-local`；③读取集群记录；若注解 `provisioning.cattle.io/fleet-workspace-name` 存在则同步更新注解；④若 Fleet 已安装且已注册：在目标 workspace 创建/更新 Fleet Cluster CR 与 Secret，成功后删除旧 workspace 的 CR/Secret；失败则回滚新对象并返回 5xx，不更新记录；⑤更新集群记录 `fleetWorkspaceName`；⑥审计 |
| 标准 | Feature 关闭返回 400；workspace 真实迁移；旧 workspace 无残留；管理集群强制 `fleet-local` |
| 边界 | 不迁移 GitRepo/Bundle；只迁移该集群的 Fleet Cluster CR 与目标 Secret；Fleet 未安装时只更新记录 |
| 依据 | remaining plan §4.4；Rancher `provisioningv2-fleet-workspace-back-population` |
| 验收 | 单测 + OrbStack 真实验收 |

#### 4.4.6 Agent-only TokenRequest 续期（无对外接口）

| 项 | 逻辑 |
| --- | --- |
| 启动 | fleet 服务启动后台循环，间隔 `FLEET_TARGET_TOKEN_RENEW_INTERVAL`（默认 1m） |
| 扫描 | 遍历受管 workspace 的 Secret，筛选标签 `kcloude.io/fleet-target=true` 且注解 `kcloude.io/fleet-token-expires-at` 非空 |
| 判断 | 若 `now + renewBefore >= expiresAt`（`renewBefore` 默认 20m），需要续期 |
| 续期 | 按注解 `kcloude.io/cluster-id`/`kcloude.io/cluster-name` 调 cluster 内部取元数据；Agent-only 集群经隧道创建新 TokenRequest（`expirationSeconds=TTL`，默认 1h，最小 600s），重新组装 kubeconfig，更新 Secret data 与过期注解；kubeconfig 模式跳过 |
| 失败 | 记录日志与审计失败；下轮重试；集群已删除时由 cleanup 钩子清理 |
| 标准 | Secret 的 token 与过期时间更新；Fleet 目标连接不中断；审计 |
| 边界 | 不修改 Fleet Cluster CR；不续期用户 kubeconfig Token |
| 依据 | remaining plan §4.4；Kubernetes TokenRequest |
| 验收 | OrbStack 真实验收（用 10m/9m/30s 观察一次续期） |

### 4.5 Fleet 资源模型与前端

- ClusterGroup：保持 `spec.selector`（`matchLabels`/`matchExpressions`）；现有 `matchLabels` 便利输入保留，但 CR 只写 `selector`。
- Fleet Cluster 字段：`clientID`、`kubeConfigSecret`、`kubeConfigSecretNamespace`、`redeployAgentGeneration`、`agentEnvVars`、`agentNamespace`、`privateRepoURL`、`templateValues`、`agentTolerations`、`agentAffinity`、`agentResources`、`hostNetwork`；注册时打 `kcloude.io/cluster-name`、`kcloude.io/cluster-display-name`、`kcloude.io/cluster-id` 标签。
- GitRepo 删除：Fleet finalizer 先清 Bundle；`keepResources` 保留已部署资源；只有 `deleteNamespace` 才删除目标命名空间；前端表单补 `keepResources`、`deleteNamespace`。
- Workspace 角色：核对 `fleetworkspace-admin/member/readonly` 与 plan 一致；保留现有 `bundledeployments`/`rolebindings` 规则（Rancher admin 需要）；删除 project 作用域的 `gitrepos` 残留。
- 前端 `fleet.jsx`：
  - GitRepo 表单补 `keepResources`、`deleteNamespace`、`branch/revision`、`pollingInterval`、`disablePolling`、`serviceAccount`、`targetNamespace`、`clientSecretName`、`helmSecretName`、`helmSecretNameForPaths`、`helmRepoURLRegex`、`caBundle`、`insecureSkipTLSVerify`、`correctDrift{enabled,force,keepFailHistory}`、`imageScanInterval`、`imageScanCommit`、`ociRegistry`；移除 `correctDriftEnabled`。
  - 列表/详情增加「查看日志」「查看资源」「强制同步」按钮；correct-drift 弹窗明确提示「影响范围是整个 GitRepo」。
  - 集群注册表单支持 workspace 选择与可选字段；显示 `fleetWorkspaceName`/注册状态。
  - 删除 GitRepo 确认文案说明 `keepResources`/`deleteNamespace` 语义。

### 4.6 标准与验收

- 两个真实集群分别注册到 workspace；GitRepo 以 `clusterSelector` 同时部署；同一集群二次注册 409。
- `force-sync` 后目标集群资源立即更新；暂停期间推 Git 不生效、恢复后生效。
- Agent-only 集群自动注册；TokenRequest 续期覆盖一次；删除集群后 Fleet 侧无残留。
- 单测覆盖：字段校验（未知字段/类型/时长/选择器）、去重 409、权限拒绝、Fleet 未安装 412、correct-drift 父 GitRepo 定位、cleanup 任务。

---

## 5. 4.5 Catalog / Helm 补齐（G01、G02、G07、G08）

### 5.1 Catalog 仓库接口

#### 5.1.1 `POST/PUT /api/workload/catalog-repos`（改造）

| 字段 | 内容 |
| --- | --- |
| 路径 | 现有 `POST /api/workload/catalog-repos`、`PUT /api/workload/catalog-repos/:id` |
| 权限 | `catalog-manage`（全局角色，对应 Rancher `clustercatalogs-manage`） |
| 请求 / 响应 | 新增字段：`enabled`（bool，缺省 true；更新时缺省保留）、`refreshInterval`（秒，≤0 取默认：HTTP/Git 3600、OCI 86400）、`exponentialBackOffValues{minWait,maxWait,maxRetries}`（秒；minWait≥1、maxWait≥minWait、maxRetries≥0）、`serviceAccount`、`serviceAccountNamespace`、`disableSameOriginCheck`（已有）；响应含 `generation`、`observedGeneration`、`numberOfRetries`、`nextRetryAt`、`conditions[]`（`Downloaded`/`OCIDownloaded`）、`status`、`error`、`charts`、`chartCount`、`versionCount` |
| 逻辑 | ①规范化并校验字段；②`generation++`，重置 `numberOfRetries=0`、`nextRetryAt=""`；③若 `enabled=false`：不下载，写条件 `False/Disabled`，保留缓存 charts，保存返回；④若 `enabled=true`：同步执行一次刷新（spec 变更立即重拉），按 5.1.3 写状态/条件/退避；⑤保存并失效缓存；⑥审计 |
| 标准 | 启停真实生效；停用仓库不下载；`refreshInterval`/退避字段生效；有审计 |
| 边界 | 不新增集群级 Repo（Q14）；`serviceAccount` 仅保存展示，不影响进程内 Helm；刷新失败不返回 5xx（记录状态），但参数校验失败 400 |
| 依据 | Rancher `ClusterRepo` `RepoSpec`（`pkg/apis/catalog.cattle.io/v1/types.go`）；remaining plan §4.5；Q14 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 5.1.2 `POST /api/workload/catalog-repos/:id/enable` / `disable`

| 字段 | 内容 |
| --- | --- |
| 路径 | 新增动作 `enable`、`disable` |
| 权限 | `catalog-manage`（全局） |
| 请求 / 响应 | 无 body；响应更新后的仓库记录 |
| 逻辑 | ①读取记录；②`enable`：`enabled=true`，重置重试/退避，立即刷新；`disable`：`enabled=false`，清空 `nextRetryAt`、`numberOfRetries=0`，写条件 `False/Disabled`，保留缓存 charts；③保存、失效缓存；④审计 |
| 标准 | 启停真实生效；停用后安装向导不出现；启用后恢复刷新 |
| 边界 | 停用不删除 charts；重复 enable/disable 幂等 |
| 依据 | Rancher `enableClusterRepo`/`disableClusterRepo`；remaining plan §4.5 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 5.1.3 定时刷新与退避（无对外接口）

| 项 | 逻辑 |
| --- | --- |
| 启动 | workload 服务启动后台循环（30 秒 tick）；启动时幂等 seed 默认仓库（见 5.1.4） |
| 到期判断 | 仅 `enabled=true`；`observedGeneration < generation` 立即；`nextRetryAt` 非空且未到跳过；否则 `lastSyncAt` 为空或 `now >= lastSyncAt + refreshInterval` 到期 |
| 成功 | `status=Active`、清空 `error`、`numberOfRetries=0`、`nextRetryAt=""`、`observedGeneration=generation`、`lastSyncAt=now`、替换 `charts`、条件 `Downloaded/OCIDownloaded=True` |
| 非 OCI 失败 | 默认策略 min 5m / max 20m / maxRetries 3；`numberOfRetries++`；若 > maxRetries：重置 0、清空 `nextRetryAt`、等 refreshInterval；否则 `nextRetryAt = now + backoff`（指数 + 20% jitter，夹在 min/max）；保留缓存 charts；条件 `Downloaded=False` |
| OCI 401/403/404 | 停止重试直到 spec 变化：`numberOfRetries=0`、`nextRetryAt=""`；条件 `OCIDownloaded=False`；保留缓存 charts |
| OCI 429 | 默认 min 1s / max 5s / maxRetries 5；`numberOfRetries++`；超过 maxRetries：重置 0、清空 `nextRetryAt`、等 refreshInterval（默认 24h）；否则 `nextRetryAt = now + backoff`；保留缓存 charts；条件 `OCIDownloaded=False` |
| 其他错误 | 等 refreshInterval；条件 False；保留缓存 charts |
| 状态字段 | `numberOfRetries`、`nextRetryAt`、`conditions`、`observedGeneration`、`lastSyncAt`、`status`、`error`；不引入进程内任务状态 |
| 标准 | 远端下线后进入退避状态，不会每轮都失败；恢复后自动续上；停用仓库不刷新 |
| 依据 | Rancher `pkg/controllers/dashboard/helm/repo.go:36-44,108-111,414-424`、`repo_oci.go`；remaining plan §4.5 |
| 验收 | 单测 + OrbStack 真实验收（用本地 HTTP 仓库模拟下线/恢复/429） |

#### 5.1.4 启动 seed（无对外接口）

| 项 | 逻辑 |
| --- | --- |
| 仓库 | `rancher-charts`、`rancher-partner-charts`（P8 启用 `rke2` Feature 后再加 `rancher-rke2-charts`） |
| 设置 | 读 system `/internal/settings`：`chart-default-url`（默认 `https://git.rancher.io/`）、`chart-default-branch`（默认 `release-v2.11`）、`partner-chart-default-url`（默认 `https://git.rancher.io/`）、`partner-chart-default-branch`（默认 `main`） |
| URL | `root + strings.TrimPrefix(repoName, "rancher-")` → `https://git.rancher.io/charts`、`https://git.rancher.io/partner-charts` |
| 行为 | 不存在则创建（type=git、gitRepo、gitBranch、enabled=true、refreshInterval=3600、status=Pending、generation=1）；存在且 URL/branch 变化则更新并重置重试；保留用户 `enabled`；刷新异步执行，失败只记状态，不阻断启动 |
| 标准 | 每次启动后记录存在且地址正确；不阻塞启动 |
| 依据 | Rancher `pkg/data/dashboard/repo.go:23-88`；remaining plan §4.5 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 5.1.5 安装向导过滤

- 前端 `helm_catalog.jsx` / `helm_apps.jsx` 只展示 `enabled !== false` 且 `charts.length > 0` 的仓库；停用仓库显示「已停用」标签但不进入安装向导。
- 后端 `resolveHelmChartSource`：仓库 `enabled=false` → 400「Catalog 仓库已停用」；无 charts 且 status Error → 400；有缓存 charts 时允许安装（即使刷新失败）。

### 5.2 Helm 操作接口

#### 5.2.1 安装：`POST /api/workload/helm-operations`（action=install，改造）

| 字段 | 内容 |
| --- | --- |
| 路径 | 现有 `POST /api/workload/helm-operations`（action=install）；不新增 `helm-apps/:id/install` |
| 权限 | `helm-operations create`，Project 作用域；下游 Helm 以调用者身份 impersonation |
| 请求 / 响应 | 请求：`action:"install"`、`cluster`、`namespace`（默认 default）、`projectId?`、`charts[]{chartName, version, releaseName?, description?, values?, annotations?}`、`timeout?`、`wait?`、`noHooks?`、`disableOpenAPIValidation?`；兼容旧单 chart 字段 `release/releaseName/repo/chart/version/chartUrl/chartSource/values/description`。响应：`helm-operations` 公开视图（意图已受理） |
| 逻辑 | ①校验参数；`charts` 为空时用旧字段合成一项；至少一项；`releaseName` 可空；②校验 namespace 不在系统保留前缀（`kube-`、`kcloude-`、`cattle-`、`local-path-storage`）；③校验 `projectId`（若提供）存在且属于该集群；④写入 `helm-operations`（payload 保存 charts 与全部选项、调用者身份），入队；⑤执行时：解析每个 chart；命名空间自动创建（以调用者身份尝试创建，失败忽略；有 projectId 时写 `field.cattle.io/projectId` 标签/注解，调 auth 绑定接口，轮询 `InitialRolesPopulated` 最多 30 秒，超时报错）；⑥单 chart 用 `helm install`（`releaseName` 为空则 `GenerateName=true`）；多 chart 按数组顺序逐个 `helm upgrade --install`（CRD chart 在前），失败即停并报告已完成项；⑦每次安装打标签 `catalog.cattle.io/cluster-repo-name=<repo>`，`annotations` 注入 Chart.yaml；⑧`timeout` 缺省用 Helm CLI 默认 5m；`wait` 缺省 false；`noHooks`→`DisableHooks`；`disableOpenAPIValidation`→`DisableOpenAPIValidation`；⑨写/更新 `workload_helm_apps`（每个 release 一行）；⑩审计 |
| 标准 | 选项真实生效（`wait=false` 不等待、`timeout` 生效、`noHooks` 跳过 hook、`disableOpenAPIValidation` 生效）；多 chart 顺序执行；失败报告已完成项；Project 命名空间绑定与条件等待生效 |
| 边界 | 不提供 `skipCRDs`/`reuseValues`/`waitForJobs`；不执行 kustomize 后处理器；系统命名空间仍禁止；`projectId` 绑定失败/超时则操作失败 |
| 依据 | Rancher `pkg/api/steve/catalog/types/rest.go:28-95`、`pkg/catalogv2/helmop/operation.go:444-447,777-840`；remaining plan §4.5 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 5.2.2 升级：`POST /api/workload/helm-apps/:id/upgrade`（改造）

| 字段 | 内容 |
| --- | --- |
| 路径 | 现有 `POST /api/workload/helm-apps/:id/upgrade` |
| 权限 | `helmapps update`，Project 作用域；下游 impersonation |
| 请求 / 响应 | 请求：`charts[]{chartName, version, releaseName, force?, resetValues?, description?, values?, annotations?}` + `timeout?`、`wait?`、`noHooks?`、`disableOpenAPIValidation?`、`force?`、`takeOwnership?`、`historyMax?`（默认 5）、`install?`（强制 true，请求值忽略）、`cleanupOnFail?`、`namespace?`、`projectId?`；兼容旧单 chart 字段。响应：`helm-operations` 公开视图 |
| 逻辑 | ①校验参数；`releaseName` 必填（升级已有 release）；②写入 `helm-operations`（payload 保存 charts/选项/调用者身份），入队；③执行时：解析 chart；命名空间自动创建/Project 绑定同 5.2.1；④对每个 chart 执行 `helm upgrade --install`：`Install=true`、`MaxHistory=historyMax`（0→5）、`Force=action.Force || chart.Force`、`ResetValues=chart.ResetValues`、`TakeOwnership=action.TakeOwnership`、`CleanupOnFail=action.CleanupOnFail`、`Wait`、`Timeout`、`DisableHooks`、`DisableOpenAPIValidation`；若 release 不存在，按 install 逻辑创建（`Force/TakeOwnership` 同样生效）；⑤不再隐式 `ReuseValues`；未传 values 使用 Chart 默认值；`resetValues=true` 重置为 Chart 默认值；⑥标签/annotations 注入同 5.2.1；⑦更新 `workload_helm_apps` 行；⑧审计 |
| 标准 | `historyMax` 反映在 release 历史条数；`force/resetValues/takeOwnership/cleanupOnFail` 生效；upgrade 恒「不存在则安装」；多 chart 失败即停并报告已完成项 |
| 边界 | `install` 请求值被忽略（恒 true）；不提供 `reuseValues`；`releaseName` 为空 400 |
| 依据 | Rancher `ChartUpgradeAction`/`ChartUpgrade`；`operation.go:434-480`；remaining plan §4.5 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 5.2.3 卸载：`POST /api/workload/helm-apps/:id/uninstall`（改造）

| 字段 | 内容 |
| --- | --- |
| 路径 | 现有 `POST /api/workload/helm-apps/:id/uninstall` |
| 权限 | `helmapps delete`（destructive action），Project 作用域；下游 impersonation |
| 请求 / 响应 | 请求 `{dryRun?, keepHistory?, noHooks?, timeout?, description?}`；响应 `helm-operations` 公开视图 |
| 逻辑 | ①写入 `helm-operations`（payload 保存选项）；②执行 `action.Uninstall`：`DryRun`、`KeepHistory`、`DisableHooks`、`Timeout`（缺省 5m）、`Description`、`IgnoreNotFound=true`、`Wait=true`（保留现有等待行为）；③`dryRun=true` 不删除 `workload_helm_apps` 行，结果 `dryRun:true`；否则成功后删除该行；④审计 |
| 标准 | `dryRun` 不产生任何变更；`keepHistory` 保留 release 历史；`noHooks` 跳过 hook；`timeout`/`description` 生效 |
| 边界 | 只卸载该行对应的 release；多 chart 应用卸载主 chart 时 CRD chart 行保留（与 Rancher 一致）；不删除目标命名空间 |
| 依据 | Rancher `ChartUninstallAction`；remaining plan §4.5 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 5.2.4 回滚：`POST /api/workload/helm-apps/:id/rollback`（改造）

| 字段 | 内容 |
| --- | --- |
| 路径 | 现有 `POST /api/workload/helm-apps/:id/rollback` |
| 权限 | `helmapps update`，Project 作用域；下游 impersonation |
| 请求 / 响应 | 请求 `{revision: int}`；响应 `helm-operations` 公开视图（含 `targetRevision`） |
| 逻辑 | ①校验 revision ≥1；②写入 `helm-operations`，入队；③执行时读取 release 历史，找到目标 revision；不存在 404/400；④读取目标 revision 的 Chart 名称/版本与用户 values（`Config`）；⑤从当前应用记录的 Catalog 仓库加载目标 Chart（`repo` 必须非空且非 `-`；否则返回明确错误）；⑥执行 `helm upgrade`：`ResetValues=true`、`ReuseValues=false`、传入目标 values、`Wait=true`、`Timeout=5m`、`MaxHistory=5`、`Description="Rolled back to revision N by Kcloude"`、标签 `catalog.cattle.io/cluster-repo-name`；⑦读取最新 release，更新 `workload_helm_apps` 行；返回 `targetRevision`、`newRevision`、`release`；⑧审计 |
| 标准 | 结果状态等于目标 revision（Chart 版本与用户 values 一致）；生成新 revision；不再调用 Helm 原生 rollback |
| 边界 | 集群同步而来、`repo` 为 `-` 的行无法定位 Chart，返回明确错误；不修改历史 release Secret |
| 依据 | remaining plan §4.5；Rancher 无独立 rollback 动作 |
| 验收 | 单测 + OrbStack 真实验收 |

#### 5.2.5 `GET /api/workload/helm-apps?projectId=`（Project 视图）

| 字段 | 内容 |
| --- | --- |
| 路径 | 现有 `GET /api/workload/helm-apps`，新增 `projectId` query |
| 权限 | `helmapps list`，Project 作用域；网关按 `projectId` 做 RBAC |
| 请求 / 响应 | 响应同现有列表；仅返回该项目命名空间内的 Helm 应用 |
| 逻辑 | ①`crud.Resource` 新增 `ListWhere` 钩子；②helm-apps 的 `ListWhere` 读取 `projectId`，调 auth `GET /internal/projects/:id` 取 `cluster` 与 `namespaces`；③追加 `cluster = ?` 与 `namespace IN (...)` 条件；无命名空间返回空列表；④projectId 无效返回 400；⑤与现有 cluster/namespace 受限过滤叠加 |
| 标准 | 只返回 Project 内应用；越权 403；无效 projectId 400 |
| 边界 | 不改变无 projectId 的现有列表行为；不跨集群 |
| 依据 | remaining plan §4.5（G08） |
| 验收 | 单测 + OrbStack 真实验收 |

#### 5.2.6 `GET /api/workload/helm-operations/:id/logs`

- 保留现有数据库日志行（Kcloude 进程内执行的等价表达，Rancher 为操作 Pod 日志流）；差异写入矩阵。
- 多 chart 操作日志包含每个 chart 的开始/成功/失败行与已完成项。

### 5.3 Auth 内部接口（供 workload 调用）

| 路径 | 权限 | 请求 / 响应 | 逻辑 / 标准 |
| --- | --- | --- | --- |
| `GET /internal/projects/:id` | 内部令牌 | → `{id, name, code, cluster, displayName, conditions, namespaces[]}` | 读取 Project 与绑定命名空间；不存在 404；不返回敏感字段 |
| `POST /internal/projects/:id/namespaces/bind` | 内部令牌 | `{cluster, namespace, actor}` → `{project, conditions, namespaces}` | ①校验 Project 存在、cluster 匹配；②用 `rbac.Authorize` 校验 actor 对 `POST /api/workload/helm-operations`（cluster/namespace/projectId）有权限，否则 403；③`assignExistingProjectNamespace`（不自动创建；命名空间不存在返回 404/400；已属其他 Project 返回 400）；④同步 Project RBAC、配额、NetworkPolicy、刷新配额用量；⑤返回 Project 条件与命名空间；⑥审计 |
| `GET /internal/projects/:id/namespaces` | 内部令牌 | → `{cluster, namespaces[]}` | 供 helm-apps Project 视图过滤；不存在 404 |

### 5.4 前端改造

- `helm_catalog.jsx`：新增启用/停用开关（调用 enable/disable）、`refreshInterval`、`exponentialBackOffValues`、`serviceAccount`、`disableSameOriginCheck` 字段；列表显示 `enabled`、`status`、`numberOfRetries`、`nextRetryAt`、`conditions`；停用仓库显示标签且不进入安装向导。
- `helm_apps.jsx`：
  - 安装表单：支持多 chart（添加/删除行，每行 chartName/version/releaseName/description/values/annotations）、`timeout`、`wait`、`noHooks`、`disableOpenAPIValidation`、`namespace`、`projectId`；`releaseName` 可空并提示自动生成。
  - 升级表单：每 chart `force`、`resetValues`；动作级 `takeOwnership`、`historyMax`、`cleanupOnFail`、`timeout`、`wait`、`noHooks`、`disableOpenAPIValidation`；`install` 恒 true 不展示可编辑开关；文案改为「未填 values 使用 Chart 默认值」。
  - 卸载弹窗：`dryRun`、`keepHistory`、`noHooks`、`timeout`、`description`。
  - 回滚：沿用按钮，提示新语义「读取目标 revision 的 Chart 与 values 执行 upgrade」。
  - 列表：新增 Project 筛选（按当前集群加载 projects，传 `projectId`）；显示 `deploymentRevision` 不适用于 Helm；显示 `repo`/`chart`/`version`/`revision`。
- `config.jsx`：按 3.4 改造 HPA 表单与列表。
- `fleet.jsx`：按 4.5 改造。
- `delivery.jsx`：删除 GitOps；Releases 暂停改为显式 `{paused}`；回滚提示使用 `deploymentRevision`；显示 `deploymentRevision` 可选。

### 5.5 标准与验收

- 16 项缺失选项全部可用并有单测（按选项组展开：install 的 timeout/wait/noHooks/disableOpenAPIValidation/namespace/projectId/charts[]/releaseName 自动生成/annotations/labels；upgrade 的 force/resetValues/takeOwnership/historyMax/install 强制/cleanupOnFail；uninstall 的 dryRun/keepHistory/noHooks/timeout/description；rollback 新语义；Project 视图）。
- 停用仓库不出现在安装向导；远端下线后进入退避状态；恢复后自动续上。
- 受限用户越权安装 403 或被下游 RBAC 拒绝。
- 多 chart 安装/升级顺序执行，失败报告已完成项。
- Project + 自动建 Namespace + `InitialRolesPopulated` 等待生效。

---

## 6. 4.6 集群删除清理（D26）

### 6.1 通用改动

- `kcloude-common/crud/crud.go`：`Resource` 新增 `InternalOnly bool`；`AutoMigrate` 跳过 `InternalOnly`；`resourceOf` 对 `InternalOnly` 返回 nil；`cleanupCluster` 仍执行其 `ClusterCleanup` 钩子（且不执行通用表删除，因为 `ClusterCleanup != nil`）。
- `kcloude-common/crud/crud.go`：`Resource` 新增 `ListWhere func(ctx context.Context, c *app.RequestContext, q ListQuery) ([]string, []any, error)`；`List` 在过滤条件后调用；错误返回 400。

### 6.2 Fleet `ClusterCleanup` 钩子

| 字段 | 内容 |
| --- | --- |
| 挂载 | fleet 服务新增占位资源 `{Name:"cluster-cleanup", InternalOnly:true, ClusterScoped:true, ClusterCleanup: cleanupFleetCluster}` |
| 权限 | 内部调用（cluster 服务 `/internal/cleanup-cluster`） |
| 逻辑 | ①读取 Fleet 设置；未安装或管理集群不可达：记录待清理任务（若可写 DB）并返回成功；②以平台身份连接管理集群；③调 cluster 内部 `GET /internal/clusters/:name` 取 `clusterId`（失败则仅按名称匹配）；④遍历所有受管 workspace（跳过 `fleet-local` 的 `local` 目标），列出 Fleet Cluster，按标签 `kcloude.io/cluster-name == cluster` 或 `kcloude.io/cluster-id == clusterId` 或名称匹配；⑤删除匹配的 Fleet Cluster CR 与受管 Secret（校验 `kcloude.io/managed=true` 与 `kcloude.io/fleet-cluster` 注解）；⑥删除失败时写入 `fleet_cleanup_tasks`（Pending）并继续；⑦审计；返回删除数量 |
| 标准 | 删除已注册到 Fleet 的集群后，workspace 内无残留 CR/Secret；Fleet 未安装时钩子直接返回成功；下游不可达时记录任务由 reconcile 补删 |
| 边界 | 不删除 `fleet-local/local`；不删除非 Kcloude 管理的 Secret；不删除 GitRepo/Bundle（属于 workspace 资源） |
| 依据 | remaining plan §4.6；P2 `security_rbac_cleanup_tasks` 模式 |
| 验收 | 单测 + OrbStack 真实验收 |

### 6.3 待清理任务 reconcile（无对外接口）

- fleet 服务启动后台循环（30 秒 tick）：读取 `fleet_cleanup_tasks` 中 `status=Pending`；重试删除 CR/Secret；成功删除任务或标记 `Done`；失败 `attempts++`、`lastError`；审计。
- Fleet 安装成功后触发一次 reconcile（或由 cluster 重试循环触发）。
- 表结构加入 `gen-seed.mjs` 并重新生成 `01_schema.sql`。

### 6.4 验收

- 删除已注册到 Fleet 的临时集群后，workspace 内无 Fleet Cluster CR 与 `kcloude-fleet-target-*` Secret。
- Fleet 未安装时删除集群不报错。
- 下游不可达时任务落库，恢复后 reconcile 补删。

---

## 7. 4.7 P4b 下线与变更清单（文档必须列出）

| 类别 | 变更 |
| --- | --- |
| 删除表 | `delivery_gitops_apps`（手工 `DROP TABLE IF EXISTS delivery_gitops_apps;`） |
| 新增表 | `fleet_cleanup_tasks`（若确认） |
| 删除接口 | `/api/delivery/gitops-apps` 及 `diff/sync/rollback`；`/api/config/hpas/:id/evaluate` |
| 新增接口 | Fleet GitRepo logs/resources、BundleDeployment force-sync/resources、集群 `fleetWorkspace`、内部 Fleet 注册/集群元数据/重试、Catalog enable/disable、Auth Project 内部接口、Workload Deployment 内部接口 |
| 删除页面/菜单 | `/delivery/gitops`、菜单「Kcloude GitOps（自有）」 |
| RBAC | 删除 `gitops-apps → gitrepos` 别名；删除 project 作用域 `gitrepos` 残留；`developerWritePrefixes` 去掉 `/api/delivery/`；保留 Fleet workspace 规则 |
| 环境变量 | 删除 `GITOPS_SYNC_INTERVAL`、`GITOPS_ALLOW_LOCAL`、`HPA_EVAL_INTERVAL`；新增 `FLEET_TARGET_TOKEN_TTL`、`FLEET_TARGET_TOKEN_RENEW_BEFORE`、`FLEET_TARGET_TOKEN_RENEW_INTERVAL` |
| 种子 | `gen-seed.mjs` 去掉 `delivery_gitops_apps`；新增 `fleet_cleanup_tasks`；重新生成 `01_schema.sql` |
| 文档 | `.env.example`、`backend/README.md`、`scripts/README.md`、`docs/RANCHER_BUSINESS_ALIGNMENT_PLAN.md`（§8.0 P4b 状态、开头状态表）、`docs/RANCHER_FEATURE_GAP_ANALYSIS.md`（G01–G09、F13、D26、E01）、remaining plan 基线/状态 |

---

## 8. 4.8 P4b 验收清单

1. 旧入口全部消失、无残留路由；`bash scripts/build-all.sh`、`bash scripts/test-all.sh`、`cd kcloude-web && npm run build`、`gofmt` 通过。
2. 发布单回滚/暂停后 K8s Deployment 真实变化；台账状态由只读同步得出。
3. HPA：平台不再改副本数；完整 `metrics` 与 `behavior` 真实写入；CPU 利用率与自定义指标 HPA 在 OrbStack 可用。
4. Fleet：双集群注册、去重 409、`force-sync`、暂停/恢复、correct-drift 影响范围提示、Agent-only 集群自动注册、TokenRequest 续期一次。
5. Helm：仓库启停与定时刷新退避、16 项选项、Project + 自动建 Namespace、多 chart、rollback 新语义、Project 视图。
6. 删除集群后 Fleet 侧无残留；Fleet 未安装时钩子成功；下游不可达任务落库并可补删。
7. 权限矩阵相关项通过（G01–G09、F13、D26、E01）。

### 8.1 环境准备步骤（确认后执行）

1. 启动 Docker 中间件与 13 个服务（按 HANDOFF §7 环境变量）；重新获取管理员令牌。
2. OrbStack 安装 metrics-server（需确认）；验证 `kubectl top nodes` 与 `metrics.k8s.io`。
3. 新建第二个 OrbStack 临时集群（已获准）；通过 Agent 或 kubeconfig 导入平台。
4. 通过 Kcloude `fleet-settings` 安装 Fleet（需确认）；验证 `fleet-local/local` 与 CRD。
5. 验收 Agent-only TokenRequest 续期时临时设置 `FLEET_TARGET_TOKEN_TTL=10m`、`FLEET_TARGET_TOKEN_RENEW_BEFORE=9m`、`FLEET_TARGET_TOKEN_RENEW_INTERVAL=30s`。
6. 验收结束后清理：删除临时集群、测试 GitRepo/Helm 应用/Project/命名空间；按确认决定是否保留 metrics-server/Fleet。

### 8.2 验收结果（2026-12-28，OrbStack 真实环境）

- 旧入口：`GET /api/delivery/gitops-apps`、`POST /api/delivery/gitops-apps/:id/{diff,sync,rollback}`、`POST /api/config/hpas/:id/evaluate` 均返回 404；前端/网关/delivery 代码无 `delivery/gitops`、`gitops-apps`、`Kcloude GitOps` 残留；验收库已按 §7 手工执行 `DROP TABLE IF EXISTS delivery_gitops_apps;`。
- 发布单：创建 v1（busybox，`deploymentRevision=2` 与 K8s Deployment 注解一致）、v2（nginx，revision=3）、回滚 v1 后 Deployment 镜像回到 busybox、revision=4、v2 状态为「已被回滚」；暂停/恢复真实写入 `spec.paused` 且状态变为「已暂停」/「发布中」；缺少 `paused` 返回 400。
- HPA：CPU HPA `p4b-hpa-cpu` 与自定义指标 HPA `p4b-hpa-custom` 均 `ScalingActive=True`；`kubectl get hpa -o yaml` 的 `metrics`/`behavior` 与平台记录一致；平台不再写 Deployment `spec.replicas`；无 metrics 创建返回 400。OrbStack 已安装 metrics-server 并保留（`kubectl top nodes` 正常）。
- Fleet：双集群 `p4b-temp`/`p4b-temp2` 注册到 `fleet-default`，GitRepo `p4b-demo` 通过 `clusterSelector` 同时部署 ConfigMap；同 workspace/跨 workspace 重复注册均 409；`force-sync` 写入 `spec.options.forceSyncGeneration=1`；暂停/恢复后 `spec.paused` 正确；`correct-drift` 返回 `affects: gitRepo:fleet-default/p4b-demo` 与影响范围提示；Agent-only 自动注册成功；TokenRequest 续期观察到过期时间 10:46:37 → 10:56:41 → 10:57:41 且 token hash 变化；正常删除集群后 Fleet CR/Secret 清理；管理集群不可达时删除 `p4b-temp3` 后 `fleet_cleanup_tasks` 落库 Pending（attempts=1），恢复后任务删除且 CR/Secret 清理；Fleet 未安装时删除 `p4b-uninstalled-test` 返回 200 且无任务。Fleet 验收后已卸载（`installStatus=NotInstalled`，Fleet CRD 0 个）。
- Helm：默认仓库 `rancher-charts`/`rancher-partner-charts` 已 seed；本地仓库 `p4b-local` 创建/刷新/停用/启用正常，停用仓库安装最终失败；`p4b-bad` 退避 `numberOfRetries` 1→2→0、恢复后 Active；单 chart 安装带 timeout/wait/noHooks/disableOpenAPIValidation/annotations/labels 成功，chart annotations 与 Helm release Secret 标签 `p4b.io/label=yes` 均可见；自动 releaseName 成功；多 chart 顺序安装成功，第二项失败时错误包含 `（已完成: p4b-fail-demo）`；upgrade 带 force/resetValues/takeOwnership/historyMax/install:false/cleanupOnFail 成功，resetValues 后 message 回到默认 `v0.1.0`；rollback revision 1 成功，targetRevision=1、newRevision=4、chart 0.1.0、values `hello-v1`；uninstall dryRun 保留应用与资源，keepHistory 卸载后 ConfigMap 删除、Helm Secret 保留 `uninstalled`、应用行删除；Project `p4b-proj` + 自动创建 namespace `p4b-proj-ns`，namespace 带 `field.cattle.io/projectId` 标签/注解，Project `InitialRolesPopulated=True`；Project 视图 `helm-apps?projectId=10&cluster=orbstack` 只返回 `p4b-proj-rel`；无效 projectId 返回 400。
- 权限矩阵：admin 全通；`p4b-owner`（cluster-owner）集群列表 200、Helm 安装 201；`p4b-member`（cluster-member）集群列表 200、Helm 安装 403、monitoring overview/alertmanager alerts/logs/logging-instances 均 200、silence 写入 403；`p4b-project`（project-member）仅见 `p4b-proj-rel`，在 `p4b-proj-ns` 安装 201，在 `p4b-helm` 安装 403；`p4b-outsider`（已删除 cluster-member 绑定）集群/Helm/监控均 403。
- 验收期间修复：Fleet chart values 写入管理集群 `apiServerURL/apiServerCA`；Agent 上报 `KCLOUDE_APISERVER_URL` 覆盖；集群 Fleet 注册状态更新改为事务 + `FOR UPDATE`；发布单等待 Deployment revision 更新；Helm 安装仅在 `projectId>0` 时写入 payload；Helm 自动 releaseName 统一生成；集群同步 Helm release 从 Secret 标签读取 Catalog 仓库；`cluster-member` 增加 logging CRD 只读 ClusterRole；Fleet 清理区分未安装与不可达并落库任务；Fleet 卸载前清理 Fleet CR finalizer；Helm `labels` 选项透传并合并到 release 标签。
- 补充验收（2026-12-28 晚）：Catalog 仓库 `p4b-refresh`（`refreshInterval=60`）观察到 `lastSyncAt` 由 19:38:59 自动更新为 19:40:14，无需手工触发；Helm upgrade 对不存在 release 的自动安装路径在 OrbStack 实测通过（删除 release 后调用 upgrade，`install:false` 仍自动创建 release v2，操作 Succeeded）；Agent-only 集群 `p4b-temp3` 自动注册通过，且将集群记录 `fleetRegistrationStatus` 清空后 30 秒重试循环自动补注册为 `Registered`。根因已定位：原 `updateClusterRecordByName` 为非事务读改写，与 `markAgentHeartbeat` 的 `FOR UPDATE` 事务并发时，心跳可能用旧记录覆盖刚写入的 `fleetRegistrationStatus`；已将 `updateClusterRecordByName`、`registerAgent`、`resetClusterRegistration` 全部改为 `SELECT ... FOR UPDATE` 事务，并增加调用 Fleet 前先落 `Pending`、成功后最多重试 3 次写 `Registered`、重试循环覆盖 `Connected` 且状态为空的集群、Fleet 回调记录错误日志。
- 清理与遗留：临时 k3d 集群 `p4b-temp`/`p4b-temp2`/`p4b-temp3`、测试 namespace/Deployment/HPA/Helm release/Project/用户/Catalog 仓库/Fleet workspace、本地 chart HTTP 与 git daemon 已清理；metrics-server 保留，Fleet 已卸载（Fleet CRD 0 个，遗留 Fleet namespace 已清理）。新增已有库迁移脚本 `backend/deploy/mysql/migrations/20261228_p4b.sql`（新增 `fleet_cleanup_tasks`、删除 `delivery_gitops_apps`），`fleet` 服务启动时也会幂等补建 `fleet_cleanup_tasks`；验收库已执行迁移脚本并验证。

---

## 9. 横切登记（remaining plan §10）

| # | 登记 | 位置 |
| --- | --- | --- |
| 1 | `knownAPIModules`、`resourceScope` | `kcloude-auth/internal/rbac/permission.go`（delivery 保留；无新模块） |
| 2 | `resourceAlias`、`PermissionForRequest` 特例、`readOnlyPostActions` | 删除 `gitops-apps` 别名；新增动作 `fleetWorkspace`/`enable`/`disable` 走默认 update；`logs`/`resources` GET 走 get |
| 3 | 内置 GlobalRole / RoleTemplate | 删除 project `gitrepos` 残留；保留 Fleet workspace 规则 |
| 4 | 网关 `Services`、`isClusterScopedPath`、`developerWritePrefixes`、`adminOnlyReadPrefixes`、`proxyRequestTimeout` | 去掉 `/api/delivery/`；无新模块 |
| 5 | 前端 `CLUSTER_SCOPED_MODULES` / `isClusterScoped`、菜单、路由 | 删除 `/delivery/gitops`；新增 Fleet/Helm 表单字段 |
| 6 | 集群删除 `cleanupServiceURLs()` / `ClusterCleanup`、`invalidateResourceCache` | Fleet 占位资源 + cleanup 钩子；去掉 `delivery_gitops_apps` |
| 7 | 表结构只改 `gen-seed.mjs` | 删除 `delivery_gitops_apps`；新增 `fleet_cleanup_tasks` |
| 8 | `.env.example`、`backend/README.md`、`scripts/README.md` | 删除/新增环境变量 |
| 9 | 矩阵与阶段记录 | `docs/RANCHER_*.md` |
| 10 | 下线旧数据手工清理语句 | `DROP TABLE IF EXISTS delivery_gitops_apps;`；`delivery_releases` 旧记录清空说明 |

---

## 10. 待用户确认的问题（汇总）

1. 是否现在开始 P4b？
2. HANDOFF §8.2：①「告警默认不带 `namespace` 标签」是否接受为最终行为？②`cluster-member` 是否补 `logs`/`logginginstances` 权限？
3. 环境新增项是否同意：OrbStack 安装 metrics-server、新建第二个 OrbStack 临时集群（已获准）、安装 Fleet；验收后 metrics-server/Fleet 保留还是卸载？
4. 凭据文件 `/tmp/kcloude-logs/admin.password` 与 `admin.mfa` 是否已另行保存？
5. 4.2 发布单 revision：是否同意新增 `deploymentRevision` 整数，旧记录回退按 `image` 回滚？
6. 4.3 HPA：是否同意保留 `current/status/metric` 只读同步字段，删除 `evaluatedAt/lastScale*`，`metrics` 改为完整 v2 + `behavior`？
7. 4.4 GitRepo：是否同意不接受 `helm`/`kustomize`（用 `fleet.yaml`）、使用 `imageScanInterval`、拒绝 `correctDriftEnabled`/`forceSyncGeneration`？
8. 4.4 Agent-only：是否同意扩展 Agent 上报 `apiServerURL`/`caData`，并新增 TokenRequest 续期环境变量？
9. 4.4 Feature：是否同意 P4b 先用 `system_settings` 键 `provisioningv2-fleet-workspace-back-population`（默认 false），P7 迁移到 Feature Flag？
10. 4.5 安装入口：是否同意保持 `POST /api/workload/helm-operations`（action=install）与 `POST /api/workload/helm-apps/:id/upgrade`，不新增 `helm-apps/:id/install`？
11. 4.5 Project 绑定：是否同意 auth 新增 `GET /internal/projects/:id`、`POST /internal/projects/:id/namespaces/bind`、`GET /internal/projects/:id/namespaces`？
12. 4.6 Fleet 清理：是否同意 `crud.Resource` 新增 `InternalOnly` + `fleet_cleanup_tasks` 表？
13. 4.5 Catalog seed：是否同意按 Rancher 源码使用 `https://git.rancher.io/charts` 与 `https://git.rancher.io/partner-charts`（而不是 plan 写的 `/rancher-charts`）？
14. 4.5 upgrade values：是否同意去掉隐式 `reuseValues`，未传 values 使用 Chart 默认值，`resetValues` 控制重置？
15. 4.1 RBAC：是否同意删除 project 作用域的 `gitrepos` 残留（保留 Fleet workspace 规则）？
