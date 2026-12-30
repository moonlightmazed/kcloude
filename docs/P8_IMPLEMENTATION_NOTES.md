# P8 实施与验收记录（2026-12-29）

对应设计：`docs/P8_DESIGN.md`；对应计划：`docs/superpowers/plans/2026-12-27-remaining-execution-plan.md` §6（L01–L20、I09、B09）。未完成与未真实验收项统一记录在 `docs/PENDING_ACCEPTANCE.md`，完成并验证后再从该文件删除。

## 已完成并验证

### 服务、数据与接入

- 新增 `kcloude-provisioning`（端口 9013，`go.work` 已登记），实现 12 张 `provisioning_*` 表与自动建表；`gen-seed.mjs` 已更新并重新生成 `01_schema.sql`，新增 `backend/deploy/mysql/migrations/20261230_p8.sql` 并已在本地库应用。
- 网关新增 `provisioning` 服务映射与 `/v1/provisioning/*path` 公共代理；RBAC 新增 provisioning 权限映射、模块登记与角色规则（`clusters-create` 含凭据/机器配置写与驱动/模板读，`cluster-owner` 覆盖集群操作）；`provisioningv2`、`rke2` 默认 Feature 改为 true。
- `kcloude-cluster` 新增 `/internal/provisioning/clusters` 创建/更新/删除与 Agent 注册 Token 签发接口，`fleet_integration.go` 补充 status/agentStatus/conditions/nodes 等元数据；`cleanup_p2.go` 支持 `importMode=provisioned` 容错清理并加入 `SVC_PROVISIONING`。
- `kcloude-agent` 新增节点引导模式（`KCLOUDE_NODE_BOOTSTRAP_TOKEN` / `bootstrap` 参数）：注册节点、拉取并应用 Plan（写配置文件、执行安装命令）、上报状态，补充单测。
- `scripts/start-all.sh`、`scripts/README.md`、`backend/README.md`、`backend/.env.example` 已补充 9013 服务、环境变量与 P8 启动/迁移说明。

### P8a 凭据、KDM、驱动、机器配置与模板

- 云凭据：按 provider 字段校验，AES-256-GCM 加密存储（`enc:v1:`），响应脱敏，创建者/admin 可见，被机器池引用删除返回 409。
- KDM：内置 K3s/RKE2 版本与驱动 schema、缓存刷新、远端抓取失败保留缓存并标记 `stale`；支持 `rke-metadata-config` / `KDM_URL`。
- 节点驱动：内置 11 个驱动，支持启停与动态驱动创建/schema 下载/二进制校验和/刷新/删除；内置驱动删除返回 409。
- 机器配置：按 provider 独立校验字段（凭据字段与机器配置字段分离），创建者/admin 可见，引用保护 409。
- 集群模板：模板/修订 CRUD、`listquestions` 默认值与回答、必填问答校验、`fromTemplate` 创建、修订级联删除。
- 本地运行时验收通过：KDM 内置版本/驱动 schema/refresh；11 个内置驱动与 amazonec2 启停；凭据创建/列表/获取/重复 409/缺字段 422/脱敏无明文；机器配置创建/列表/校验 422；模板/修订/问答默认与回答。

### P8b Custom 集群、节点 Plan 与生命周期

- 供给集群：Custom 集群创建/查询/更新/暂停/恢复/强制同步/日志 SSE 与 JSON/导出导入 YAML/从模板创建；创建者自动获得 `cluster-owner`。
- 注册与节点：注册 Token 哈希校验与密文展示、注册命令/manifest/Windows/insecure 命令、重置注册；节点注册换发一次性节点凭据（仅存哈希）、Plan 拉取与状态上报。
- 节点 Plan：`rke.cattle.io/v1` Plan 包含安装脚本、`/etc/rancher/<distro>/config.yaml`、`registries.yaml`、附加清单、Agent manifest 与加入参数；worker 等待首个 server 就绪。
- 控制器与集群回写：机器/Plan 协调循环、状态与条件（Provisioned/Updated/Waiting/Upgraded/ETCD/Ready/AgentConnected 等）、回写集群主记录与供给日志。
- 本地运行时验收通过：Custom 集群创建返回注册命令/manifest；Token 复用；server 节点注册与 Plan 内容校验；错误节点凭据 401；上报 Active 后集群 Active 且条件 Provisioned/Ready/ETCD=True；重置注册后旧 Token 401；worker 加入地址 `https://10.0.0.10:6443`；2/2 节点 Active；机器列表；日志 SSE/JSON。

### P8c 升级、快照、轮换、删除与权限

- 升级：更新 `kubernetesVersion` 生成升级意图与 Upgrading/Upgraded 条件，递增 generation 更新节点 Plan，逐节点上报后完成；本地模拟 `v1.32.5+k3s1 -> v1.31.6+k3s1` 验收通过。
- etcd 快照：按需创建/列表/删除、恢复意图与节点回报回填状态；本地模拟快照回填 Completed、恢复、删除快照验收通过。
- 证书/加密密钥轮换：轮换意图、generation、条件与节点回报回填；本地模拟验收通过。
- 机器与删除：机器列表、unmanaged 登记接口、forceDelete、SSH 密钥下载与审计接口；云机器池创建 Pending 机器并标注「云驱动已实现、未真实验收」；Custom 集群删除同步删除平台集群记录；删除/缩容时尝试调用 cluster 内部 drain，失败记录警告。
- 导出导入与引用保护：exportYaml/importYaml 创建与更新、fromTemplate、必填问答 422、导出含 machineConfigs；凭据/机器配置被引用 409；云集群删除后配置可删除；凭据/模板删除与修订级联。
- 动态驱动：创建、schema 下载、二进制校验和、停用、active 过滤、删除均通过。
- RBAC/可见性：经网关创建临时用户 `p8alice`/`p8bob` 并绑定 `clusters-create`；alice 凭据仅本人可见，bob 获取/删除 403；alice 创建并暂停/删除自己的集群，bob 暂停 403。测试后已清理用户与绑定。

### P8 前端页面（2026-12-30 补齐）

- `kcloude-web/src/pages/provisioning.jsx` 新增 RKE2/K3s 供给集群、机器配置、集群模板、机器、etcd 快照与轮换页面；保留 P9 托管集群、Kontainer 驱动、云凭据页面。
- 新增路由 `/provisioning/provisioned`、`/provisioning/machine-configs`、`/provisioning/templates`、`/provisioning/machines`、`/provisioning/snapshots` 与菜单入口；页面提供创建/编辑/暂停/恢复/同步/删除供给集群、注册命令与重置、KDM 版本选择、`enableNetworkPolicy` 开关、机器配置 CRUD、模板/修订/问答与 fromTemplate 创建、机器 cordon/uncordon/drain/forceDelete/SSH 密钥、快照创建/删除/恢复与证书/加密密钥轮换。
- 本地运行时验证：KDM 版本、Custom 集群创建/注册命令/暂停/恢复/同步/更新/删除、`enableNetworkPolicy` 记录同步、机器配置创建/删除、模板/修订/listquestions/fromTemplate 创建与删除、快照/恢复/轮换意图与删除；测试数据清理后 `p8-*` 计数为 0。
- `cd kcloude-web && npm run build` 通过（3070 modules）；无头浏览器登录后加载 P8 五个页面 smoke 通过（无页面/接口错误）。表单交互验收仍记录在 `docs/PENDING_ACCEPTANCE.md`。

## 验收环境处理

- 本地验收期间临时调整的 `system_settings.mfa=false` 与 `agent-tls-mode=system-store` 已通过系统设置接口恢复为 `true` / `strict`。
- 临时用户/绑定、凭据、机器配置、模板、集群、机器、Plan、注册 Token、动态驱动与 `p8-*` 测试数据已清理（相关表与 `cluster_ops` 检查计数为 0）；临时验收脚本与 Token 文件已删除。
- 验收期间未打印或写入管理员密码、登录 Token、节点/注册 Token。

## 门禁

- `bash scripts/build-all.sh` 通过（17 个模块）。
- `bash scripts/test-all.sh` 通过（17 个模块；含新增 provisioning、agent bootstrap 与 RBAC provisioning 权限映射测试）。
- `cd kcloude-web && npm run build` 通过。

## 未完成与未验收

见 `docs/PENDING_ACCEPTANCE.md`「P8 未完成与未验收项」：真实 k3s/RKE2 节点引导与安装、云驱动真实 API、真实 S3/KMS/etcd 快照、节点运维动作与 unmanaged 运行时验收、KDM 远端/stale 运行时、模板强制非管理员路径、机器池滚动并发与升级分批/drain、Plan 中快照/轮换执行指令与 `machineSelectorConfig`/`agentEnvVars` 消费、P8 前端浏览器验收。

## 2026-12-30 本地收尾与运行时验收补充

- **Plan 配置与执行指令**：`machineSelectorConfig` 按 `machineLabelSelector`/`match`（`matchLabels`/`matchExpressions` In/NotIn/Exists/DoesNotExist）合并进节点配置；`renderClusterConfig` 增加 etcd 快照/保留与 S3 参数（兼容 `bucket`/`bucketName`）；`buildNodePlan` 生成 `operations`（etcd-snapshot、etcd-restore、rotate-certificates、rotate-encryption-keys，仅 server 节点）；Agent `applyBootstrapPlan` 支持 `install.apply=false` 与执行 Plan operations 并回报各 generation；修复按 `cluster+nodeName` 查询 Plan 避免跨集群同名节点取错 Plan。
- **周期快照、保留与从快照建集群**：新增 cron 解析/调度（`maybeScheduleEtcdSnapshot`）、保留清理（`pruneEtcdSnapshots`）与 generation 持久化；创建集群支持 `snapshotName`/`restoreSnapshot`/`rkeConfig.etcd.snapshotRestore`/`etcdSnapshotRestore.snapshotName` 并校验格式。本地运行时验证 `p8sched-*` 生成周期快照、节点 Plan 带 etcd-snapshot op；`p8restore-*` 从快照创建后节点 Plan 带 etcd-restore op；快照/证书/加密密钥轮换回报 Completed。
- **滚动替换与升级编排**：机器池按 `maxUnavailable` 先增后减，旧机器 Active 后才清理，未就绪旧机器直接重建；修复 pendingReplacements 计数导致超出并发的问题。运行时以 `maxUnavailable=1` 更新池 role，仅创建一个替换机器（`pool-1-r3`），另一槽位未并发创建。升级新增 `upgradeTargetsForMachines`/`stageUpgrade`（控制面优先、worker 分批、可选 drain/uncordon）；运行时 2 server + 2 worker 从 `v1.31.6+k3s1` 升到 `v1.32.5+k3s1`，最终 `upgrade.status=Completed`、`phase=Active`。
- **Agent 环境变量与多实例协调**：`agentEnvVars` 注入 Agent manifest（支持 value/valueFrom 与校验），集群创建/更新同步 `agentEnvVars`/`agentDeploymentCustomization`/PSA 模板；托管集群 operation 增加数据库 claim/release（`claimHostedOperation`/`releaseHostedOperationClaim`）。
- **P8 前端浏览器验收**：修复供给集群状态对象渲染、切换 Tab 后托管集群凭据列表不刷新（`Tabs destroyOnHidden`）；浏览器验证创建供给集群、注册命令/Agent manifest 展示、编辑关闭 `enableNetworkPolicy`（C08 开关提交）、删除、创建模板与 `fromTemplate` 创建（模板仍被集群引用时删除返回 409 保护）。截图与日志保存在本地验收环境，未提交。
- **剩余真实环境项**：真实 k3s/RKE2 节点 bootstrap、真实云机器、真实 etcd/S3/KMS 执行、真实节点 drain/etcd 成员移除、模板强制非管理员路径、机器配置/节点动作/快照按钮浏览器点击仍见 `docs/PENDING_ACCEPTANCE.md`。
