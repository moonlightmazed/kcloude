# 未完成与未验收清单

> 规则：只记录尚未完成或尚未真实验收的事项；后续阶段的新增项继续追加到本文件；某项完成并验证后，从本文件删除对应记录，并在阶段实施记录中保留验收证据。

## P6 残余项

- [ ] **真实 rke2 CIS 未验证**：本轮仅用真实 k3s（k3d + k3s v1.32.5+k3s1）验证 CIS provider、扫描与报告链路，尚未在真实 rke2 集群复验。
- [ ] **k3s 标准扫描结果语义未逐项分析**：`k3s-cis-1.11` 扫描 132 项全部 fail；报告生成、同步与下载链路正常，但尚未逐项核对 kube-bench 失败原因是否均为环境/基准差异。
- [ ] **外部通知渠道未端到端验证**：证书到期通知已通过本地 Webhook 验证；短信、邮件、企业微信、钉钉、Slack、PagerDuty 等渠道仍需真实凭据后验证。
- [ ] **OrbStack 原生 VolumeSnapshot 能力未验收**：OrbStack 本身不提供 VolumeSnapshot CRD；本轮通过临时安装 external-snapshotter + csi-driver-host-path 验证真实快照与跨命名空间恢复，测试组件已卸载，原生能力仍受环境限制。

## P7 未完成与未验收项

### 9.1 用户、Token 与认证

- [ ] `first-login` 首登管理员路径、`no-default-admin` 启动路径、不活跃用户清理定时/dry-run、`mustChangePassword` 重置密码后登录拦截、用户删除级联清理（Token/偏好/属性/Provider token）尚未逐项运行时验收（代码已实现）。
- [ ] `kubeconfig-default-token-ttl-minutes` 与 `kubeconfig-generate-token=false` 的真实 kubeconfig 生成流程尚未运行时验收。

### 9.2 RBAC 补齐

- [ ] `restricted-admin` 细粒度限制矩阵未逐项验证；`aggregatedroletemplates` 下游聚合 ClusterRole 未在 OrbStack 真实创建/绑定验收；GlobalRole `inheritedClusterRoles` 与全局命名空间访问未补单测；系统账号动作白名单未实现。
- [ ] webhook 27 条规则尚未逐条对照 Rancher v2.11.0 源码补齐，`docs/P7_WEBHOOK_RULES.md` 目前只记录已落位的校验。

### 9.3 集群管理补齐

- [ ] `agentDeploymentCustomization`、`agent-tls-mode`（strict/system-store）、`cacerts`、Agent 调度 Feature manifest 仅单测，未在 OrbStack 各验一次。
- [ ] `managed-system-upgrade-controller` 自动安装 system-upgrade-controller chart 尚未实现（当前 `upgradeKubernetes` 仍要求集群预装 SUC）。
- [ ] `importYaml` 未运行时验收；D23 集群认证 Token/用户属性下发等价性测试未补；P04 多活隧道仅记录为 HA 设计项，未实现。

### 9.4 资源面补齐

- [ ] Service selector `matchExpressions` 未支持：Kubernetes Service spec 只有 `selector` map，当前仍只支持 `k=v`；需确认是否改为在表单/策略层校验或明确不纳入。
- [ ] Ingress 空 host 自动生成、PVC `volumeMode`/`dataSource`/`selector`、StorageClass `mountOptions`/`allowedTopologies`/默认类原子切换尚未在 OrbStack 真实验收。
- [ ] Windows 工作负载仅单测校验，未在真实 Windows 节点验收；Agent informer 新增资源与 5 分钟 resync 仅单测，断线重连后全量对齐未验收。
- [ ] C09 命名空间删除保护核对记录未写入矩阵文档；Secret `values` 按 `secrets get` 授权仅管理员验证，普通用户/项目角色权限矩阵未验证。
- [ ] 工作负载 `terminal` 旧动作名仍保留作为兼容别名（前端已改用 `exec`/`execTicket`），是否彻底下线需确认。

### 9.5 设置与 Feature Flag

- [ ] 品牌、横幅、Logo、链接前端仅 `npm run build` 通过，未在浏览器截图留档；`auditRetention`/`mfa`/`license` 前后端默认值一致性未逐项核对。

### 9.6 用户通知（H14）

- [ ] 5 类通知已通过 `/internal/notify` 验证创建与已读，但真实事件源（真实扫描失败、真实备份 Stalled、真实升级失败、真实 Agent 断连、真实证书临期）未逐一触发验收；通知按 admin/集群 owner 的可见范围权限矩阵未验证。

### 9.7 审计对齐

- [ ] kubeconfig 代理 `/k8s/clusters/*` 与 `/v1/cluster-shell`、`/v1/pod-terminal`、`/v1/tool-proxy` 的审计覆盖未逐条验收；401/403 全部拒绝路径未逐条核对。
- [ ] Syslog 与 Kafka 审计转发未真实验证（Webhook 已真实验证）；审计文件轮换仅单测，未做真实轮换；DB/ES 按 `auditRetention` 的时间推进留存清理未验收。

### 9.9 清理与总回归

- [ ] 假成功全量检查未完成（目前只做了旧设置键/旧角色/占位定向扫描）；权限矩阵全量回归未执行；最终版矩阵与下线清单（表、接口、页面、菜单、RBAC、环境变量）未汇总。

## P8 未完成与未验收项

### 已实现、尚未真实验收

- [ ] **真实 k3s/RKE2 节点引导与安装**：本轮通过 API 模拟节点注册、Plan 拉取、配置/附加清单/Agent manifest 校验与状态上报，未在真实节点或容器实际执行 `bootstrap.sh` 安装 k3s/RKE2、写入配置并加入集群；server/worker 双节点真实就绪、Windows bootstrap 未实机验收。
- [ ] **云驱动真实 API 与云机器生命周期**：11 个内置驱动与动态驱动的 schema 下载、二进制校验和、启停、删除已验收；云机器池当前仅生成 Pending 机器记录，未调用真实云 API 创建/查找/删除云主机，也未验证真实云资源清理。
- [ ] **真实 etcd 快照/恢复、S3 与 KMS**：快照创建/列表/删除/恢复意图、状态条件与节点回报回填已验收；真实 etcd 快照执行、S3 上传/下载/保留、从快照建集群、证书与加密密钥轮换的节点侧执行、KMS provider 未验收。
- [ ] **节点运维动作与 unmanaged 节点**：`cordon`/`uncordon`/`drain`、`forceDelete`、`sshkeys` 与 unmanaged 节点登记接口已实现，但未在真实集群节点上验收；SSH 密钥下载审计仅代码实现，未运行时核对审计记录。
- [ ] **KDM 远端地址与离线 stale 运行时**：KDM 版本解析、远端抓取失败保留缓存并标记 `stale` 有单测；本地运行时仅验证内置版本/驱动 schema 与缓存刷新，未接入真实远端 KDM 或本地镜像服务。
- [ ] **模板强制与模板成员路径**：集群模板/修订/问答与 `fromTemplate` 创建已验收；`cluster-template-enforcement` 对非管理员拒绝、模板成员 CRTB/项目绑定与创建者 owner 的完整组合未逐项运行时验收。
### 尚未实现或能力缺口

- [ ] **机器池滚动替换与升级编排**：机器池配置变更目前直接删除旧记录并重建，未实现 `maxUnavailable` 并发、先增后减与 etcd 成员安全移除；`upgradeStrategy` 已校验/存储，但未实现控制面优先、worker 分批并发与按策略 drain，当前升级会将所有节点 Plan 同步切到目标版本。
- [ ] **节点 Plan 与快照/轮换执行指令**：etcd 快照/恢复、证书轮换、加密密钥轮换目前只有意图、条件与节点回报回填，Plan 未携带节点执行步骤，引导 Agent 也未执行这些操作；周期快照、快照保留与从快照建集群未实现，S3 仅记录配置未执行上传/下载。
- [ ] **Plan 配置消费缺口**：`machineSelectorConfig` 尚未按节点选择器合并进节点 Plan；`agentEnvVars` 已校验/存储并同步到集群记录，但尚未注入 Agent manifest；`agentDeploymentCustomization` 已接入 Agent manifest 生成，未在 OrbStack 逐项验收。
- [ ] **P8 前端交互验收**：供给集群、机器配置、集群模板、机器、etcd 快照与轮换页面及路由/菜单已实现，`npm run build` 通过，P8 API 已做本地运行时验证，无头浏览器登录后页面加载 smoke 通过；未逐项点击验收表单、注册命令展示、模板问答与节点动作。

## P9 未完成与未验收项

### 已实现、尚未真实验收

- [ ] **真实 AKS/EKS/GKE 云 API 与凭据**：AKS（Azure AD client credentials + ARM REST）、EKS（SigV4 + EKS REST + 本地 STS 预签名 Token）、GKE（Service Account JWT RS256 + OAuth Token + GKE REST）已通过 `httptest` 单测与本地模拟云 API 验收；真实云端点路径/请求字段/权限、真实凭据轮换、限流与错误码映射尚未在真实云环境验证。
- [ ] **真实云端 kubeconfig 可用性与资源同步**：AKS/EKS/GKE 创建/导入返回的 kubeconfig 已加密存储、内部接口可解密，EKS/GKE 刷新续期 Token 在模拟环境通过；未用真实托管集群验证 kubeconfig 可连接、Agent 注册、节点/工作负载/监控/负载数据同步与平台全部集群功能。
- [ ] **真实云删除、导入与升级回滚**：模拟云验收覆盖云端删除、仅移出平台（`deleteFromCloud=false`）、导入已有集群、升级失败重试后回滚期望版本；真实云异步删除/节点池清理、真实导入已有集群（含 AKS 凭据列表/EKS describe/GKE describe）、真实升级与失败回滚行为未验收。
- [ ] **高级配置字段真实生效**：AKS/EKS/GKE 网络、私有集群、节点池自动伸缩/标签/污点、监控/日志等配置已完成校验与透传/归一化存储，未逐项在真实云端验证实际生效；AKS/EKS/GKE 驱动元数据仅内置模拟数据，未接入真实 Rancher kontainer-driver 元数据源验证。
- [ ] **P9 前端交互验收**：托管集群、云凭据、Kontainer 驱动页面与路由/菜单已实现，`npm run build` 通过，无头浏览器登录后页面加载 smoke 通过；未逐项点击验收创建/导入/更新/刷新/删除/驱动管理与「未验收」提示展示。

### 尚未实现或能力缺口

- [ ] **M06/M08 operator 方案**：按 Q7 采用自研控制器，不安装 Rancher operator chart 与 `aks/eks/gke.cattle.io` CRD；operator 权限下发与 operator 生命周期未实现（由 provisioning 控制器直接解密云凭据并执行协调等价覆盖）。
- [ ] **M05 命令式 API 扩展与配置字段全集**：已实现 `PUT /api/provisioning/clusters/:id` 期望状态、generation、条件与控制器下发；未实现 Rancher `imperative-api-extension` 的独立 API 扩展，配置字段未逐项对齐 `aks.cattle.io/v1`、`eks.cattle.io/v1`、`gke.cattle.io/v1` 全量表单。
- [ ] **C08 集群级 `enableNetworkPolicy` 前端交互验收**：开关已实现并通过单测与本地运行时验收（`enableNetworkPolicy=false` 时删除 Rancher 管理的 `np-default`/`np-default-allow-all`，恢复 true 后重建；保留用户自定义策略）；P8 前端表单已提供开关，页面加载 smoke 通过，未在浏览器点击验收开关提交。
- [ ] **多实例控制器协调**：协调循环与数据库原子刷新 claim 已实现，但运行时仅按单实例验收；多副本并发执行 create/update/delete 任务与 leader 选主未实现/未验收。

## P10 未完成与未验收项

### 已实现、尚未真实验收

- [ ] **P10 前端交互验收**：集群工具、Istio VirtualService/DestinationRule、Gatekeeper ConstraintTemplate/Constraint 页面与菜单/路由已实现，`npm run build` 通过，无头浏览器登录后页面加载 smoke 通过（无页面/接口错误）；未逐项点击验收安装/升级/配置/卸载/删除 CRD/打开工具 UI 与表单提交。
- [ ] **NeuVector 完整就绪与真实安全能力**：chart 安装、工具目录状态、launch 票据与 `/v1/tool-proxy` 代理（经 Kubernetes Service proxy 访问 NeuVector Manager UI 返回 200）已在 OrbStack 验证；本轮 `106.0.0+up2.8.5` chart 内置 `neuvector-internal-certs` 的 `ca.crt` 到期时间为 2026-05-17，当前日期下 controller 因证书校验失败无法 Ready，安装 10 分钟超时；需在有效证书/真实环境复验 controller Ready、enforcer/scanner 与安全策略功能。
- [ ] **Longhorn 完整安装、状态与 Launch**：已补齐 `longhorn-crd` 前置 chart；OrbStack 单节点上 `longhorn-manager` CrashLoopBackOff、`longhorn-driver-deployer` 未就绪，安装超时；Docker Desktop 迁移后未重新等待完整超时；未在满足 open-iscsi/multipath 等前置条件的多节点集群验收存储、UI Launch 与卷操作。
- [ ] **Istio 全功能与真实流量**：已在 OrbStack 与 Docker Desktop 验证安装（关闭 Kiali）、VirtualService/DestinationRule CRUD/kubectl 一致、Feature 开关 412；未验证 Kiali、Ingress Gateway 真实流量、mTLS/AuthorizationPolicy 与 Istio 1.22 在新版 Kubernetes 上的完整兼容性（安装日志提示 Istio 1.22 已 EOL）。
- [ ] **Gatekeeper 版本与策略类型覆盖**：Catalog 无 106.0.0，使用 release-v2.11 Catalog 最新 `104.0.1+up3.13.0`；已验证模板/约束 CRUD 与真实 Pod 拒绝/放行；未逐项验证其他内置策略模板、审计/变更 webhook、dryrun 违规统计回填与高可用副本。
- [ ] **真实 air-gap 镜像与离线 chart 源**：chart 下载支持 `CLUSTER_TOOL_CHART_BASE_URL` / `OBSERVABILITY_CHART_BASE_URL` 覆盖，本地通过公网 charts.rancher.io 验收；未验证离线镜像与内网 air-gap 环境。
- [ ] **alerting-drivers 在 Docker Desktop arm64 的安装**：chart 的 `prom2teams`/`sachet` 镜像仅提供 amd64，Docker Desktop Kubernetes 节点为 arm64，kubelet 报 `no match for platform in manifest` 导致安装超时；OrbStack 上已验证 1/1 就绪。需在 amd64 节点或提供 arm64/多架构镜像后复验。

### 尚未实现或能力缺口

- [ ] **P8 前端浏览器验收**：供给集群、机器配置、集群模板、机器、etcd 快照与轮换页面已实现并通过构建；未在浏览器逐项验收。
- [ ] **多实例工具操作队列**：工具安装/升级/卸载复用 `workload_helm_operations` 落库与进程内队列 worker；多副本同时消费同一操作、跨实例互斥与 leader 选举未实现/未验收。
- [ ] **P5 旧页面入口收敛**：`/api/observability/stacks*` 已委托到 cluster-tools，Monitoring/Logging 页面 API 已切换到 cluster-tools；页面中的旧组件状态卡片仍保留「安装/卸载」按钮语义，未在浏览器确认与统一集群工具页的导航/文案收敛。

## 后续阶段（尚未开始）

- [ ] 暂无新阶段；后续按 `docs/PENDING_ACCEPTANCE.md` 逐项收尾与验收。
