# P8 集群供给编码级设计（RKE2 / K3s）

对应计划：`docs/superpowers/plans/2026-12-27-remaining-execution-plan.md` §6（L01–L20、I09、B09）。本文是 P8 的编码级设计，按 Q6 已定方向细化到服务、数据表、节点 Plan 格式、状态机与控制器清单；实现分 P8a/P8b/P8c 三步，每一步都过构建、测试与前端构建门禁。

## 1. 服务与边界

- 新增服务 `kcloude-provisioning`（模块 `provisioning`，默认端口 `9013`，二进制 `kcloude-provisioning`）。
- 供给专属数据表、控制器、节点 Plan 与公开引导接口全部归 `kcloude-provisioning`。
- 集群主记录仍归 `kcloude-cluster`：创建供给集群时 provisioning 通过内部接口 `POST /internal/provisioning/clusters` 在 `cluster_clusters` 写入 `importMode=provisioned` 的记录；状态/条件/版本/节点数通过 `PUT /internal/provisioning/clusters/:name` 回写；删除时先清理供给资源再调用 `DELETE /internal/provisioning/clusters/:name`。
- 跨服务只走内部 HTTP（`X-Internal-Token` + 网关认证标记），不直接读写其他模块的表。
- 复用现有 Agent 隧道；`kcloude-agent` 增加节点引导模式（`KCLOUDE_NODE_BOOTSTRAP_TOKEN`），负责拉取并执行节点 Plan、上报状态。

## 2. 数据表（模块前缀 `provisioning_`）

所有表沿用 `id / name / data JSON / created_at / updated_at` 结构，迁移脚本 `backend/deploy/mysql/migrations/20261230_p8.sql`，同时写入 `backend/deploy/scripts/gen-seed.mjs` 与 `01_schema.sql`。

| 表 | 唯一键 | data 关键字段 | 说明 |
| --- | --- | --- | --- |
| `provisioning_cloud_credentials` | `name` | `providerType, description, creator, encryptedData, dataKeys, createdAt, updatedAt` | 凭据映射使用 AES-256-GCM 加密（`enc:v1:` 前缀）；响应只返回脱敏值；仅创建者与 admin 可见 |
| `provisioning_node_drivers` | `name` | `displayName, builtin, active, url, checksum, uiUrl, whitelistDomains, schema, binaryPath, binarySha256, refreshedAt, lastError` | 内置驱动 ∪ 动态驱动；启停生效；`whitelistDomains` 保留但不做 UI 代理 |
| `provisioning_kdm_cache` | `name`（`k3s` / `rke2` / `driver-schema:<name>`） | `payload, fetchedAt, stale, source, error` | KDM 元数据缓存；刷新失败保留缓存并标记 `stale:true` |
| `provisioning_machine_configs` | `provider + name` | `provider, name, creator, fields, createdAt, updatedAt` | 按 provider 分资源；字段来自驱动 schema 校验；仅创建者与 admin 可见 |
| `provisioning_clusters` | `name` | `clusterId, name, description, labels, annotations, creator, owners, fleetWorkspaceName, kubernetesVersion, spec, rkeConfig, paused, generation, observedGeneration, status, conditions, upgradeStrategy, etcd, registries, additionalManifest, nodePools, createdAt, updatedAt` | 供给 spec/status/条件/意图 generation；集群名全局唯一 |
| `provisioning_cluster_logs` | 自增 | `cluster, timestamp, level, message, generation` | 供给日志，`GET /:id/logs` 以 SSE 输出 |
| `provisioning_registration_tokens` | `tokenHash`（name 列） | `clusterId, clusterName, tokenEnc, createdBy, expiresAt, status, createdAt` | Token 哈希用于校验，密文仅用于 cluster-owner 重新展示命令；可重置 |
| `provisioning_machines` | `cluster + name` | `cluster, name, poolName, role, nodeName, hostname, internalIP, externalIP, version, status, conditions, providerID, configName, managed, drainBeforeDelete, sshKeys, createdAt, updatedAt` | 机器/节点记录；unmanaged 节点登记为 `managed=false` |
| `provisioning_node_plans` | `cluster + nodeName` | `cluster, nodeName, machineName, generation, plan, appliedGeneration, status, conditions, updatedAt` | 节点 Plan 与执行回执 |
| `provisioning_etcd_snapshots` | `cluster + name` | `cluster, name, generation, status, createdAt, location, size, s3, snapshotName` | 按需/周期快照意图与回填；真实创建由节点执行后回报 |
| `provisioning_cluster_templates` | `name` | `displayName, description, creator, spec, members, defaultRevision, createdAt, updatedAt` | 集群模板；`members[]{permission,resourceType,resourceName,roleTemplateName}` |
| `provisioning_cluster_template_revisions` | `templateName + revision` | `templateName, revision, spec, questions, createdAt` | 模板修订；`listquestions` 渲染问题与默认值 |

## 3. 接口面与授权

模块 `provisioning`，除注明外均为全局资源；集群相关路由按集群作用域校验。

| 接口 | 动作 | RBAC / 可见性 |
| --- | --- | --- |
| `GET/POST /api/provisioning/cloud-credentials`、`GET/PUT/DELETE /:id` | 凭据 CRUD；响应脱敏；被 machine pool 引用删除返回 409 | `clusters-create` 写；读取仅创建者与 admin |
| `GET/POST /api/provisioning/node-drivers`、`POST /:id/activate\|deactivate\|refresh`、`DELETE /:id` | 内置/动态驱动；刷新下载 schema/二进制到缓存目录 | `nodedrivers-manage`；`clusters-create` 可读列表 |
| `GET /api/provisioning/kdm/versions?distro=k3s\|rke2`、`GET /api/provisioning/kdm/driver-schema?name=`、`POST /api/provisioning/kdm/refresh` | 版本/驱动 schema/缓存刷新 | 登录用户可读（ScopeSelf）；refresh 需要 `settings-manage`（映射为 settings update） |
| `GET/POST /api/provisioning/machine-configs/:provider`、`GET/PUT/DELETE /:id` | 按 provider 校验字段并存储 | `clusters-create`；仅创建者与 admin；被 machine pool 引用删除 409 |
| `POST /api/provisioning/clusters`、`POST /clusters/fromTemplate`、`POST /clusters/importYaml` | 创建供给/Custom 集群或从模板创建 | `clusters-create`；创建者自动成为 `cluster-owner`（CRTB） |
| `GET /api/provisioning/clusters`、`GET /:id` | 列表/详情（spec+status+条件） | 集群可见即可；按签名集群白名单过滤 |
| `PUT /api/provisioning/clusters/:id` | 升级版本、伸缩 pool、滚动替换配置 | cluster-owner；递增 generation 触发协调 |
| `POST /:id/pause\|resume\|sync` | 暂停/恢复/强制同步 | cluster-owner |
| `GET /:id/logs` | 供给日志 SSE | cluster-owner |
| `GET /:id/exportYaml`、`POST /clusters/importYaml`、`POST /:id/importYaml` | 导出/导入集群 YAML（含机器配置） | cluster-owner / clusters-create |
| `GET /:id/registration`、`POST /:id/registration/reset` | server/worker 命令、Windows 命令、insecure 命令、manifest；Token 哈希存储可重置 | cluster-owner |
| `GET /api/provisioning/machines?cluster=`、`POST /machines` | 机器列表；登记 unmanaged 节点 | cluster-owner |
| `POST /api/provisioning/machines/:id/cordon\|uncordon\|drain\|forceDelete`、`GET /:id/sshkeys` | 节点动作与密钥下载（审计） | cluster-owner |
| `GET/POST /api/provisioning/clusters/:id/etcd-snapshots`、`DELETE /clusters/:id/etcd-snapshots/:name`、`POST /:id/restore` | 快照意图/恢复意图 generation 递增与状态 | cluster-owner |
| `POST /:id/rotateCertificates`、`POST /:id/rotateEncryptionKeys` | 轮换意图 generation 递增与条件 | cluster-owner |
| `GET/POST/PUT/DELETE /api/provisioning/cluster-templates`、`/cluster-template-revisions`、`POST /revisions/:id/listquestions` | 模板/修订/问答 | `clustertemplates-create` / `clustertemplaterevisions-create` |

公开引导接口（无需登录令牌，使用一次性 bootstrap Token 校验）：`POST /v1/provisioning/register`、`GET /v1/provisioning/plan`（节点凭据）、`POST /v1/provisioning/plan/status`、`POST /v1/provisioning/nodes/:id/report`。

## 4. 节点 Plan 格式（`rke.cattle.io/v1` Plan）

```yaml
apiVersion: rke.cattle.io/v1
kind: Plan
metadata:
  name: <cluster>-<nodeName>
  namespace: <cluster>
spec:
  clusterName: <cluster>
  nodeName: <nodeName>
  role: server | worker
  distro: k3s | rke2
  kubernetesVersion: v1.32.5+k3s1
  install:
    script: curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=... sh -
    env: {}
  files:
    - path: /etc/rancher/k3s/config.yaml
      content: |
        ...
  join:
    server: https://<first-server-ip>:6443
    token: <cluster-join-token>
    insecure: false
  manifests:
    - name: additional-manifest
      content: |
        ...
  commands:
    - name: install
      command: <install command>
status:
  appliedGeneration: 0
  conditions: []
```

规则：
1. 引导 Token 在节点注册时一次性换发节点凭据（`np_` 前缀，仅存哈希）；节点凭据只用于所属集群的 Plan 拉取与状态上报。
2. `machineGlobalConfig` 渲染为 `/etc/rancher/<distro>/config.yaml`；`registries` 渲染为 `/etc/rancher/<distro>/registries.yaml`（含 auth/TLS）；`additionalManifest` 与 Agent manifest 进入 `manifests`；系统组件版本来自 KDM。
3. 角色决定加入方式：server/etcd 使用 server 安装参数，worker 使用 `K3S_URL/K3S_TOKEN` 或 RKE2 `server:`；首个 server 就绪前 worker 条件为 `Waiting`。
4. etcd/control-plane 升级先于 worker，并发与 drain 由 `upgradeStrategy` 控制；节点 Plan generation 递增后由引导 Agent 拉取并执行。
5. etcd 节点移除记录安全移除意图，强制删除需显式参数；节点动作复用 cluster 节点逻辑（内部调用 cluster 节点 API，失败时记录错误不伪造成功）。
6. 供给集群首次就绪后，附加清单包含现有 P2 Agent manifest，集群自动以 Agent 模式接入平台。
7. 删除：按 pool `drainBeforeDelete` drain → 删除机器 → 清理云资源 → 调用 cluster 内部删除；`importMode=provisioned` 沿用 Agent 容错语义，下游失败不阻断平台清理并记录警告。

## 5. 状态机与条件

集群阶段：`Pending → Provisioning → Active`；失败 `Failed`；暂停 `Paused`（`spec.paused=true` 时控制器跳过协调）；删除中 `Removing`（失败可重试并记录 `deleteError`）。

- 协调输入：`generation`（spec 变化递增）、`observedGeneration`、节点/机器状态、节点 Plan 回执、升级/快照/轮换意图 generation。
- 条件全集：`Provisioned, Updated, Waiting, Upgraded, CertsGenerated, ETCD, PreBootstrapped, AgentDeployed, PullingImages, SystemUpgradeControllerDeployed, DefaultProjectCreated, SystemProjectCreated, Ready, AgentConnected`。
- 控制器循环（5s，可按 `PROVISIONING_RECONCILE_INTERVAL` 配置）：
  1. 跳过 paused / deleting；比对 generation，生成/更新机器与节点 Plan。
  2. Custom 集群（无 machinePools）：等待节点通过 bootstrap Token 注册；首节点注册后 `Provisioned=True`；节点全部就绪且 Agent 连接后 `Ready=True`；否则保持 `Provisioning/Waiting`。
  3. 云机器池：调用驱动创建/删除机器（驱动接口可插拔，内置驱动未真实云验收），机器状态驱动集群状态；滚动替换按 `maxUnavailable`/并发策略。
  4. 升级：按 `upgradeStrategy` 计算待升级节点，控制面先、worker 后；递增节点 Plan generation；失败写 `Upgraded=False`。
  5. 快照/轮换：按 generation 推进条件；真实执行由节点回报，未回报保持进行中，不伪造成功。
  6. 回写 cluster 记录（status/conditions/version/nodes），写供给日志。
- 删除流程：`DELETE /clusters/:id` 标记 `Removing` → 按 pool 顺序 drain（调用 cluster 内部节点 drain）→ 删除机器（云驱动/本地记录）→ 清理节点 Plan/Token/快照 → 调用 cluster 内部删除 → 清理本模块表；失败记录 `deleteError` 并允许重试。

## 6. 控制器清单

| 控制器 | 职责 | 验收 |
| --- | --- | --- |
| ClusterReconciler | generation、条件、状态回写、日志 | 单测 |
| NodePlanReconciler | 生成/更新节点 Plan、升级/轮换/快照指令、回执状态 | 单测 + 模拟节点 |
| MachineReconciler | pool 期望数量、机器记录、unmanaged、drain/forceDelete | 单测 |
| NodeDriverReconciler | 驱动刷新/缓存/启停 | 单测 |
| KDMRefresher | 定时刷新与离线兜底 | 单测 |
| TemplateReconciler | 从模板创建成员 CRTB 与问答校验 | 单测 |

## 7. 实现拆分

- **P8a**：服务骨架/表/迁移/网关与 RBAC 接入；cloud-credentials（AES-GCM/脱敏/引用 409）、node-drivers、KDM 缓存与离线兜底、machine-configs、cluster-templates/revisions 与问答。
- **P8b**：Custom 集群创建/查询/更新/暂停/同步/日志/导出导入；注册 Token/命令/manifest；机器列表与 unmanaged；节点 Plan 生成与引导 Agent 模式；集群/机器/Plan 控制器；Agent manifest 接入。
- **P8c**：升级策略与滚动、etcd 快照/恢复、证书/加密密钥轮换、删除流程与云资源清理、模板创建集群、私有仓库/调度定制、SSH 密钥下载审计。

## 8. 验收边界

- 单测覆盖：凭据加解密与脱敏、KDM 缓存/离线 stale、驱动 schema 与启停、机器配置校验、集群配置→k3s/rke2 config 与 Plan、状态机、升级策略、模板问答、删除流程、注册命令内容。
- 本地运行时：启动 `kcloude-provisioning`，经网关验证凭据/KDM/驱动/模板/Custom 集群/注册命令/节点注册与 Plan/升级意图/快照/轮换/删除；尝试 OrbStack 特权容器跑 k3s 模拟节点，若环境不支持则记录【未验收】。
- 云驱动、真实 S3 快照、KMS：代码与单测实现，界面/文档标注「已实现、未真实验收」。
