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

### 9.2 RBAC 补齐

- [ ] `restricted-admin` 细粒度限制矩阵运行时未逐项验证（已补单测矩阵 `global_access_test.go`）；`aggregatedroletemplates` 下游聚合 ClusterRole 未在 OrbStack 真实创建/绑定验收（代码已实现）。
- [ ] 系统账号动作白名单与拒绝审计已实现并有单测，未在真实集群/项目范围做运行时越权验收。

### 9.3 集群管理补齐

- [ ] `cacerts`、Agent 调度 Feature manifest 仅单测，未逐项运行时验收（`agentDeploymentCustomization` 与 `agent-tls-mode` 的 Agent manifest 已运行时验收，见 P8 记录）。
- [ ] `managed-system-upgrade-controller` 自动安装已实现、内部安装接口与 SUC 安装已运行时验证；缺 CRD 时 `upgradeKubernetes` 自动安装并重试的端到端真实集群升级未验收（单测覆盖）。
- [ ] D23 集群认证 Token/用户属性下发等价性测试未补；P04 多活隧道仅记录为 HA 设计项，未实现。
- [ ] P7 webhook 剩余差异：LDAP 属性白名单与过滤器语法校验未实现；`nodedriver` 被引用删除限制已实现但未做单测/运行时验收；`RoleTemplate` 删除被 GlobalRole 继承引用检查已实现但未做单测/运行时验收（`administrative` 校验已补单测）。Secret RBAC 引用保护与 `gr-owner`/`grb-owner` 标签保护在 Kcloude 资源模型下 not-applicable（详见 `docs/P7_WEBHOOK_RULES.md` 结论）。

### 9.4 资源面补齐

- [ ] Service selector `matchExpressions` 未支持：Kubernetes Service spec 只有 `selector` map，当前仍只支持 `k=v`；需确认是否改为在表单/策略层校验或明确不纳入。
- [ ] Ingress 空 host 自动生成、PVC `volumeMode`/`dataSource`/`selector`、StorageClass `mountOptions`/`allowedTopologies`/默认类原子切换尚未在 OrbStack 真实验收。
- [ ] Windows 工作负载仅单测校验，未在真实 Windows 节点验收；Agent informer 新增资源与 5 分钟 resync 仅单测，断线重连后全量对齐未验收。
- [ ] Secret `values` 按 `secrets get` 授权仅管理员验证，普通用户/项目角色权限矩阵未验证。

### 9.6 用户通知（H14）

- [ ] 5 类通知已通过 `/internal/notify` 验证创建与已读，但真实事件源（真实扫描失败、真实备份 Stalled、真实升级失败、真实 Agent 断连、真实证书临期）未逐一触发验收；通知按 admin/集群 owner 的可见范围权限矩阵未验证。

### 9.7 审计对齐

- [ ] kubeconfig 代理 `/k8s/clusters/*` 与 `/v1/cluster-shell`、`/v1/pod-terminal`、`/v1/tool-proxy` 的审计覆盖未逐条验收；401/403 全部拒绝路径未逐条核对。
- [ ] 审计文件轮换仅单测，未做真实轮换；DB/ES 按 `auditRetention` 的时间推进留存清理未验收。

### 9.9 清理与总回归

- [ ] 假成功全量检查未完成（目前只做了旧设置键/旧角色/占位定向扫描）；权限矩阵全量回归未执行；最终版矩阵与下线清单（表、接口、页面、菜单、RBAC、环境变量）未汇总。

## P8 未完成与未验收项

### 已实现、尚未真实验收

- [ ] **真实 k3s/RKE2 节点引导与安装**：本轮通过 API 模拟节点注册、Plan 拉取、配置/附加清单/Agent manifest 校验与状态上报，未在真实节点或容器实际执行 `bootstrap.sh` 安装 k3s/RKE2、写入配置并加入集群；server/worker 双节点真实就绪、Windows bootstrap 未实机验收。
- [ ] **云驱动真实 API 与云机器生命周期**：11 个内置驱动与动态驱动的 schema 下载、二进制校验和、启停、删除已验收；云机器池当前仅生成 Pending 机器记录，未调用真实云 API 创建/查找/删除云主机，也未验证真实云资源清理。
- [ ] **真实 etcd 快照/恢复、S3 与 KMS**：快照创建/列表/删除/恢复意图、状态条件与节点回报回填已验收；节点 Plan 执行指令、周期快照/保留、从快照建集群已本地模拟验收；真实 etcd 快照/恢复执行、S3 上传/下载/保留、证书与加密密钥轮换的节点侧真实执行、KMS provider 未验收。
- [ ] **节点运维动作与 unmanaged 节点**：`cordon`/`uncordon`/`drain`、`forceDelete`、`sshkeys` 与 unmanaged 节点登记接口已实现，但未在真实集群节点上验收；SSH 密钥下载审计仅代码实现，未运行时核对审计记录。
- [ ] **KDM 远端地址与离线 stale 运行时**：KDM 版本解析、远端抓取失败保留缓存并标记 `stale` 有单测；本地运行时仅验证内置版本/驱动 schema 与缓存刷新，未接入真实远端 KDM 或本地镜像服务。
- [ ] **模板强制与模板成员路径**：集群模板/修订/问答与 `fromTemplate` 创建已验收；`cluster-template-enforcement` 对非管理员拒绝、模板成员 CRTB/项目绑定与创建者 owner 的完整组合未逐项运行时验收。

### 尚未实现或能力缺口

- [ ] **真实节点 drain 与 etcd 成员安全移除**：机器池滚动替换（按 `maxUnavailable` 先增后减）与升级编排（控制面优先、worker 分批、可选 drain/uncordon）已实现并通过本地运行时验收；真实节点 drain 与 etcd 成员安全移除未实现/未验收。
- [ ] **P8 前端交互验收（剩余）**：供给集群创建/注册命令展示/编辑/网络隔离开关/删除、模板创建与 `fromTemplate` 创建已浏览器验收；机器配置、机器节点动作（cordon/uncordon/drain/forceDelete/SSH 密钥）、快照/轮换按钮与注册 Token 重置未在浏览器逐项点击验收。

## P9 未完成与未验收项

### 已实现、尚未真实验收

- [ ] **真实 AKS/EKS/GKE 云 API 与凭据**：AKS（Azure AD client credentials + ARM REST）、EKS（SigV4 + EKS REST + 本地 STS 预签名 Token）、GKE（Service Account JWT RS256 + OAuth Token + GKE REST）已通过 `httptest` 单测与本地模拟云 API 验收；真实云端点路径/请求字段/权限、真实凭据轮换、限流与错误码映射尚未在真实云环境验证。
- [ ] **真实云端 kubeconfig 可用性与资源同步**：AKS/EKS/GKE 创建/导入返回的 kubeconfig 已加密存储、内部接口可解密，EKS/GKE 刷新续期 Token 在模拟环境通过；未用真实托管集群验证 kubeconfig 可连接、Agent 注册、节点/工作负载/监控/负载数据同步与平台全部集群功能。
- [ ] **真实云删除、导入与升级回滚**：模拟云验收覆盖云端删除、仅移出平台（`deleteFromCloud=false`）、导入已有集群、升级失败重试后回滚期望版本；本地浏览器已通过 mock 云走通创建/刷新/更新/仅移出/导入/删除，真实云异步删除/节点池清理、真实导入已有集群（含 AKS 凭据列表/EKS describe/GKE describe）、真实升级与失败回滚行为未验收。
- [ ] **高级配置字段真实生效**：AKS/EKS/GKE 网络、私有集群、节点池自动伸缩/标签/污点、监控/日志等配置已完成校验与透传/归一化存储，未逐项在真实云端验证实际生效；AKS/EKS/GKE 驱动元数据仅内置模拟数据，未接入真实 Rancher kontainer-driver 元数据源验证。

### 尚未实现或能力缺口

- [ ] **M05 配置字段全集**：已实现 `PUT /api/provisioning/clusters/:id` 期望状态、generation、条件与控制器下发；`imperative-api-extension` 独立 API 扩展按 Q7 不纳入，配置字段未逐项对齐 `aks.cattle.io/v1`、`eks.cattle.io/v1`、`gke.cattle.io/v1` 全量表单。
- [ ] **多实例控制器协调**：托管集群操作 claim 已实现并有单测；仅单实例运行时验收，未做双实例并发运行时验收，leader 选主未实现。

## P10 未完成与未验收项

### 已实现、尚未真实验收

- [ ] **P10 前端交互验收（剩余）**：Istio VirtualService/DestinationRule 创建/删除、Monitoring 配置弹窗、Gatekeeper ConstraintTemplate 列表/Constraint 创建删除已浏览器验收；集群工具安装/升级/卸载/删除 CRD/打开工具 UI 未在浏览器逐项点击验收。
- [ ] **NeuVector 完整就绪与真实安全能力**：chart 安装、工具目录状态、launch 票据与 `/v1/tool-proxy` 代理（经 Kubernetes Service proxy 访问 NeuVector Manager UI 返回 200）已在 OrbStack 验证；本轮 `106.0.0+up2.8.5` chart 内置 `neuvector-internal-certs` 的 `ca.crt` 到期时间为 2026-05-17，当前日期下 controller 因证书校验失败无法 Ready，安装 10 分钟超时；需在有效证书/真实环境复验 controller Ready、enforcer/scanner 与安全策略功能。
- [ ] **Longhorn 完整安装、状态与 Launch**：已补齐 `longhorn-crd` 前置 chart；OrbStack 单节点上 `longhorn-manager` CrashLoopBackOff、`longhorn-driver-deployer` 未就绪，安装超时；Docker Desktop 迁移后未重新等待完整超时；未在满足 open-iscsi/multipath 等前置条件的多节点集群验收存储、UI Launch 与卷操作。
- [ ] **Istio 全功能与真实流量**：已在 OrbStack 与 Docker Desktop 验证安装（关闭 Kiali）、VirtualService/DestinationRule CRUD/kubectl 一致、Feature 开关 412；未验证 Kiali、Ingress Gateway 真实流量、mTLS/AuthorizationPolicy 与 Istio 1.22 在新版 Kubernetes 上的完整兼容性（安装日志提示 Istio 1.22 已 EOL）。
- [ ] **Gatekeeper 版本与策略类型覆盖**：Catalog 无 106.0.0，使用 release-v2.11 Catalog 最新 `104.0.1+up3.13.0`；已验证模板/约束 CRUD 与真实 Pod 拒绝/放行；未逐项验证其他内置策略模板、审计/变更 webhook、dryrun 违规统计回填与高可用副本。
- [ ] **真实 air-gap 镜像与离线 chart 源**：chart 下载支持 `CLUSTER_TOOL_CHART_BASE_URL` / `OBSERVABILITY_CHART_BASE_URL` 覆盖，本地通过公网 charts.rancher.io 验收；未验证离线镜像与内网 air-gap 环境。
- [ ] **alerting-drivers 在 Docker Desktop arm64 的安装**：chart 的 `prom2teams`/`sachet` 镜像仅提供 amd64，Docker Desktop Kubernetes 节点为 arm64，kubelet 报 `no match for platform in manifest` 导致安装超时；OrbStack 上已验证 1/1 就绪。需在 amd64 节点或提供 arm64/多架构镜像后复验。

### 尚未实现或能力缺口

- [ ] **多实例工具操作队列**：原子 claim、心跳与失联恢复已实现并有单测；未做双实例并发运行时验收，leader 选举未实现。
- [ ] **P5 旧页面入口收敛**：`/api/observability/stacks*` 已委托到 cluster-tools，Monitoring/Logging 页面 API 已切换到 cluster-tools；页面中的旧组件状态卡片仍保留「安装/卸载」按钮语义，未在浏览器确认与统一集群工具页的导航/文案收敛。

## 后续阶段（尚未开始）

- [ ] 暂无新阶段；后续按 `docs/PENDING_ACCEPTANCE.md` 逐项收尾与验收。
