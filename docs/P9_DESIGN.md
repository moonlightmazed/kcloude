# P9 托管集群与集群驱动编码级设计

对应计划：`docs/superpowers/plans/2026-12-27-remaining-execution-plan.md` §7（M01–M08）。按 Q7：与 P8 共用 `kcloude-provisioning`，自研控制器直接调用云 API/REST 适配器，不安装 operator chart；无真实云环境，代码与单测通过可配置的模拟云 API 验证，界面与接口响应标注「已实现、未真实验收」。

## 1. 服务与数据

- 服务仍为 `kcloude-provisioning`（端口 9013，模块 `provisioning`）。
- 新增表 `provisioning_kontainer_drivers`（`id/name/data JSON/...`，唯一键 `name`）：`displayName, builtin, active, url, checksum, uiUrl, schema, configSchema, refreshedAt, lastError, createdAt, updatedAt`。内置 `aks`、`eks`、`gke` 由服务启动时幂等写入；内置可停用不可删除，动态驱动可刷新/删除。
- 托管集群状态复用 `provisioning_clusters` 表，记录带 `hosted=true, provider=aks|eks|gke`、`config`（原始/归一化的 `aksConfig`/`eksConfig`/`gkeConfig`）、`nodePools`（统一期望节点池）、`cloudCredentialName`、`imported`、`operation`（落库任务状态）、`lastRefreshAt/lastRefreshError`、`refreshing/refreshStartedAt`、`conditions`、`observedGeneration/generation`、`endpoint/apiServer`、`currentVersion/kubernetesVersion`、`nodePoolStatus` 等字段。
- 平台集群主记录仍在 `cluster_clusters`：新建托管集群写入 `importMode=hosted`，导入已有托管集群写入 `importMode=kubeconfig`；云 API 返回 kubeconfig 后由 provisioning 用共享 `k8s.EncryptSecret` 加密，通过集群内部接口写入 `kubeconfigEnc`，并回写端点/版本/状态/条件。`cluster` 服务对 `hosted` 模式在无 kubeconfig 时跳过同步、清理失败沿用容错语义。
- 迁移脚本 `backend/deploy/mysql/migrations/20261231_p9.sql`，同步更新 `gen-seed.mjs` 与 `01_schema.sql`；`system_settings` 新增 `aks-refresh`、`eks-refresh`、`gke-refresh`（默认 300 秒，0 表示关闭周期刷新）。

## 2. 接口面（模块 `provisioning`）

| 接口 | 权限 | 说明 |
| --- | --- | --- |
| `GET/POST /api/provisioning/kontainer-drivers`、`DELETE /:id`、`POST /:id/activate\|deactivate\|refresh\|delete` | `kontainerdrivers-manage` 管理；`clusters-create` 可读 | 列表支持 `?active=true`；动态驱动创建 `{name, url, checksum}` 并下载元数据；内置删除 409；刷新失败保留旧 schema 并写 `lastError`；写审计 |
| `POST /api/provisioning/clusters`（托管创建） | `clusters-create`，创建者自动 `cluster-owner` | 请求含 `aksConfig`/`eksConfig`/`gkeConfig` 之一；校验集群名、驱动启用、凭据存在且 provider 匹配（aks→azure、eks→amazonec2、gke→gce）、凭据归属、配置字段；创建平台集群记录（`importMode=hosted`）与供给记录，写 create 意图与 generation，立即返回 201；后台控制器调云 API |
| `POST /api/provisioning/clusters`（托管导入） | 同上 | 请求带 `import: true` 与 provider 配置；平台记录 `importMode=kubeconfig`；控制器调云 API 获取端点与 kubeconfig，加密存入集群记录，成功后 `Ready=True` |
| `GET /api/provisioning/clusters`、`GET /:id` | 集群可见 | 返回 spec（provider、provider 配置、cloudCredentialName、nodePools、kubernetesVersion、imported）与 status（conditions、endpoint、currentVersion、nodePools 当前状态、operation、lastRefreshAt/Error、backend/frontendUpdateSynced、acceptance=unverified） |
| `PUT /api/provisioning/clusters/:id` | cluster-owner | 仅托管集群：标签/描述、版本升级、`nodePools[]` 伸缩（count/min/max）写期望状态并 generation++，写 update 意图；控制器下发云端；失败重试上限后回滚到云端当前版本并写条件 |
| `POST /api/provisioning/clusters/:id/refresh` | cluster-owner | 立即同步上游（AKS 描述、EKS 描述+节点组、GKE 描述）；EKS/GKE 同时续期 kubeconfig Token 并回写；同步中 409；云 API 失败返回 503 并记录 `lastRefreshError` |
| `DELETE /api/provisioning/clusters/:id` | cluster-owner | 请求 `{deleteFromCloud}` 默认 true：写 delete 意图，控制器调云 API 删除后清理平台集群记录与供给记录，失败重试并写 `deleteError`，可再次 DELETE 重试；`deleteFromCloud=false` 立即只移出平台 |
| `POST /api/provisioning/clusters/:id/sync` | cluster-owner | 托管集群等价触发 refresh |

所有写动作写审计；云凭据只在控制器内存解密使用，不写日志/响应；响应不返回 kubeconfig。

## 3. 控制器与状态

- 5 秒循环（`PROVISIONING_RECONCILE_INTERVAL`）与显式动作触发后台协程；任务状态全部落 `provisioning_clusters.data.operation`，重启后可恢复，不使用进程内 map 作为任务状态。
- 条件：`Created`、`Updated`、`Ready`、`Waiting`、`BackendUpdateSynced`、`FrontendUpdateSynced`；状态：`Provisioning`、`Active`、`Updating`、`Deleting`、`Failed`；导入成功置 `Ready=True`。
- 操作：`create`（调云创建，轮询云状态；EKS 集群 Active 后确保节点组）、`import`（描述云集群并生成 kubeconfig）、`update`（伸缩节点池/升级版本，成功后 `Updated/BackendUpdateSynced/FrontendUpdateSynced=True`）、`delete`（云删除后清理平台记录）。失败最多重试 3 次（`PROVISIONING_RETRY_BASE` 控制退避基数，默认 2s），耗尽后写失败条件；升级失败读取云端当前版本回滚期望版本。
- 周期刷新按 `aks-refresh`/`eks-refresh`/`gke-refresh`（默认 300s）执行；刷新使用数据库原子 claim（`refreshing/refreshStartedAt`），同步中返回 409，进程重启不会留下内存锁。

## 4. 云适配器

- 定义 `hostedCloudProvider` 接口：`Create/Get/Update/Delete/Kubeconfig`，由 AKS/EKS/GKE 三个 REST 客户端实现，环境变量可覆盖模拟端点：`AKS_API_BASE_URL`、`AZURE_AUTH_BASE_URL`、`EKS_API_BASE_URL`、`GKE_API_BASE_URL`、`GKE_AUTH_BASE_URL`。
- AKS：Azure AD client credentials 获取 Bearer Token；ARM `managedClusters` 与 `agentPools` 创建/描述/伸缩/升级/删除；`listClusterUserCredential` 返回 kubeconfig。
- EKS：AWS SigV4 签名；`CreateCluster`、`DescribeCluster`、`ListNodegroups/DescribeNodegroup`、`CreateNodegroup/UpdateNodegroupConfig/DeleteNodegroup`、`UpdateClusterVersion`、`DeleteCluster`；kubeconfig 使用本地生成的 STS `GetCallerIdentity` 预签名 `k8s-aws-v1` Token 与集群 CA；刷新时重新生成 Token。
- GKE：Service Account JWT（RS256）换取 OAuth Token；`clusters` 创建/描述/升级、`nodePools` 创建/setSize/autoscaling/删除；kubeconfig 使用 CA 与 OAuth Token；刷新时续期 Token。
- 云 API 调用失败不伪造成功；错误信息脱敏，不包含凭据。

## 5. 验收边界

- 单测：KontainerDriver 启停/内置保护/刷新校验；托管配置校验与凭据 provider 匹配；节点池归一化；云客户端 AKS/EKS/GKE 的创建、描述、伸缩、升级、删除、kubeconfig/Token 续期与错误路径（httptest 模拟云 API）；AWS SigV4/STS Token 格式；条件/重试/回滚辅助逻辑；RBAC 权限映射。
- 本地运行时：启动模拟云 API 与 provisioning，经网关验证驱动管理、AKS/EKS/GKE 创建/导入/刷新/伸缩/升级/删除、deleteFromCloud=false、错误路径与 RBAC；真实云环境未验收。
- 前端：托管集群与 Kontainer 驱动页面标注「已实现、未真实验收」，仅做构建门禁，浏览器验收记入待验收清单。
