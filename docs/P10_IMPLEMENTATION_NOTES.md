# P10 实施与验收记录（2026-12-30）

对应设计：`docs/P10_DESIGN.md`；对应计划：`docs/superpowers/plans/2026-12-27-remaining-execution-plan.md` §8（O01–O06、F06）。未完成与未真实验收项统一记录在 `docs/PENDING_ACCEPTANCE.md`。

## 已完成并验证

### 服务、接口与入口迁移

- `kcloude-workload` 新增 `cluster_tools.go` / `cluster_tools_helm.go`：7 个工具目录、values/schema/覆盖校验、状态查询（含旧兼容字段、job、CRD 状态）、`/api/workload/cluster-tools*`、`/v1/tool-proxy/:cluster/:tool[/path]` 与落库 `workload_helm_operations` 操作（`cluster-tool-*`）。
- `helm_operations.go` 支持 `cluster-tool-*` 操作分派与审计（resource `cluster-tools`），不刷新 helm-app；`main.go` 注册路由。
- `kcloude-gateway` 注册 `/v1/tool-proxy/*path` 代理到 workload；`kcloude-observability` 新增 `stack_delegate.go`，`/api/observability/stacks*` 委托到 cluster-tools 并保留旧响应结构；`stack.go` 旧实现保留供单测。
- 前端 `src/api/cluster_tools.js` 与 `src/api/observability.js` 切换；新增 `src/pages/cluster_tools.jsx` 与路由/菜单。
- RBAC：新增 `cluster-tools` 等资源别名与权限映射（GET→get，install/upgrade/configure/launch→update，uninstall/remove-crds→delete，ScopeCluster）；Istio/Gatekeeper 资源加入 cluster/project 角色规则；cluster-member 只读；`p10_test.go` 通过。
- 迁移 `backend/deploy/mysql/migrations/20261231_p10.sql` 将 `istio-virtual-service-ui` 设为 true；`kcloude-system` Feature 默认值改为 true。同时修复 `20261229_p7.sql` 中 `security_roles` 列名 `role`→`name`，使全量迁移可在新库顺序执行。

### Istio 与 Gatekeeper 专属资源

- `kcloude-network` 新增 `istio_resources.go`：`istio-virtual-services`、`istio-destination-rules` live resources（`networking.istio.io/v1beta1`）与 `istio-virtual-service-ui` Feature 中间件（关闭 412）。
- `kcloude-config` 新增 `gatekeeper.go`：`gatekeeper-templates` live resource（`templates.gatekeeper.sh/v1beta1`）与 `/api/config/gatekeeper-constraints` CRUD（动态 discovery `constraints.gatekeeper.sh/v1beta1`）。
- 前端新增 `istio.jsx`、`gatekeeper.jsx` 与对应路由/菜单；`npm run build` 通过。

### 本地运行时验收（OrbStack，2026-12-29）

- Monitoring：状态查询通过（P5 既有安装，7 个工具目录可见）。
- Logging：真实安装 ready；`configure`（`disablePvc=true`）升级成功；`uninstall` 成功且 CRD 保留；`remove-crds` 删除 CRD；重装 ready。
- alerting-drivers：首次因 `patch-sa` hook 镜像失败，设置 kubectl hook 镜像覆盖后卸载失败 release 并重装成功，prom2teams/sachet 1/1。
- Istio：安装 `106.0.0+up1.22.1`（`kiali.enabled=false`、默认 NodePort；尝试 ClusterIP 与 chart 固定 nodePort 冲突失败并记录）；`configure` 升级成功；VirtualService/DestinationRule 创建/列表/获取/更新/删除通过，`kubectl` 看到更新后的 hosts；Feature 关闭时列表 412，恢复 true 成功。
- Gatekeeper：安装 `104.0.1+up3.13.0`（`replicas=1`）ready；创建 ConstraintTemplate 后 CRD 自动生成；创建约束后无 `owner` 标签 Pod 被 `validation.gatekeeper.sh` 拒绝、带标签 Pod 创建成功；约束 dryrun 更新与删除、模板删除通过；`configure` 升级成功。
- NeuVector：安装 `106.0.0+up2.8.5` 两次均在 10 分钟超时；controller 日志报 chart 内置 `neuvector-internal-certs` CA 已过期（到期 2026-05-17，当前日期 2026-12-29），cert-upgrader 等待 controller rollout 形成循环。Launch API 返回 200，ticket→cookie→Kubernetes Service proxy 访问 Manager UI 返回 200 且 `Location` 重写正确。
- Longhorn：补 `CRDChartName=longhorn-crd` 后重装仍 10 分钟超时；`longhorn-manager` CrashLoopBackOff、`longhorn-driver-deployer` Init 未就绪（OrbStack 单节点前置条件不足），未验收 UI Launch 与存储。

### 本地运行时验收（Docker Desktop，2026-12-30）

OrbStack 被用户删除后，本地环境迁移到 Docker Desktop（Kubernetes v1.36.1，3 节点，arm64，含 Rosetta binfmt）。重建 MySQL/Redis/ES/Kafka 容器、按 `01_schema.sql` + 全部迁移初始化数据库，启动 14 个后端与前端，导入 `docker-desktop` 集群（kubeconfig 模式）并等待平台管理员下游 ClusterRoleBinding 同步。已在 Docker Desktop 复验：

- Monitoring：`rancher-monitoring` 安装成功并 ready（使用 `OBSERVABILITY_KUBECTL_REPOSITORY=rancher/kubectl`、`OBSERVABILITY_KUBECTL_TAG=v1.33.9` 覆盖 hook 镜像）。
- Logging：安装 ready → `configure` 升级成功 → `uninstall` 成功且 CRD 保留 → `remove-crds` 删除 CRD → 重装 ready。
- Istio：安装 `106.0.0+up1.22.1`（`kiali.enabled=false`）ready；VirtualService/DestinationRule CRUD 与 `kubectl` 一致；Feature 关闭列表 412、恢复 true 成功；删除资源通过。
- Gatekeeper：安装 `104.0.1+up3.13.0`（`replicas=1`）ready；创建 ConstraintTemplate 自动生成 CRD；创建约束后无 `owner` 标签 Pod 被 `validation.gatekeeper.sh` 拒绝、带标签 Pod 创建成功；约束更新/删除与模板删除通过。
- alerting-drivers：chart 安装因 `rancher/mirrored-idealista-prom2teams:4.2.1` 与 `rancher/mirrored-messagebird-sachet:0.3.1` 仅提供 amd64 镜像、Docker Desktop Kubernetes 节点为 arm64，kubelet 报 `no match for platform in manifest` 而超时；已确认不是 P10 代码问题，记录为环境限制。
- NeuVector / Longhorn：沿用 OrbStack 已知限制（chart 内置证书在当前日期过期、单节点/前置条件不足），本轮未在 Docker Desktop 重新等待完整超时；Launch 代理逻辑沿用 OrbStack 真实代理验证。

### 单测与门禁

- 新增 `kcloude-workload/cmd/server/cluster_tools_test.go`、`kcloude-network/cmd/server/istio_resources_test.go`、`kcloude-config/cmd/server/gatekeeper_test.go`、`kcloude-auth/internal/rbac/p10_test.go`，均通过。
- `bash scripts/build-all.sh` 通过（17 个模块全部编译通过）；`bash scripts/test-all.sh` 通过（17 个模块测试通过，含新增 cluster_tools/istio_resources/gatekeeper/p10 RBAC 测试）；`cd kcloude-web && npm run build` 通过（3070 modules，仅 chunk 体积提示）。

## 验收环境处理

- 本地 MFA 系统设置保持/恢复为 `true`，管理员已绑定 MFA；管理员密码、TOTP 与 Token 仅保存在 `/tmp/kcloude-logs/` 权限 600 文件，未打印到文档。
- 本地验收工具（Monitoring/Logging/Istio/Gatekeeper）与测试资源在提交前清理或保留状态以 `docs/PENDING_ACCEPTANCE.md` 为准；不删除既有用户数据。
- 本轮修复 p7 迁移脚本列名问题；未改动 `01_schema.sql`（P10 无新表）。

## 未完成与未验收

见 `docs/PENDING_ACCEPTANCE.md`「P10 未完成与未验收项」：前端浏览器验收、NeuVector 完整就绪、Longhorn 完整安装/Launch、Istio 全功能/真实流量、Gatekeeper 策略类型覆盖、真实 air-gap、多实例工具操作队列、P5 旧页面入口收敛；以及 P8/P9 前端、C08 开关、P7 残余项等后续本地可完成缺口。

## 浏览器 smoke（2026-12-30）

- 使用无头 Chromium 登录本地前端（admin + TOTP），依次加载 P8/P9/P10 共 12 个页面：`/provisioning/clusters`、`/provisioning/provisioned`、`/provisioning/machine-configs`、`/provisioning/templates`、`/provisioning/machines`、`/provisioning/snapshots`、`/provisioning/drivers`、`/workloads/cluster-tools`、`/network/istio-virtual-services`、`/network/istio-destination-rules`、`/config/gatekeeper-templates`、`/config/gatekeeper-constraints`；全部页面目标文本存在、无 HTTP 4xx/5xx 页面错误、无未捕获 pageerror。仅 `ProvisionedClusters` 出现一条 Ant Design `useForm` 未连接告警（不影响渲染/提交），表单交互与安装/卸载按钮未逐项点击，继续记入待验收。

## 2026-12-30 本地收尾与运行时验收补充

- **系统升级控制器自动安装**：`kcloude-workload` 新增 `systemUpgradeControllerTool`（chart `system-upgrade-controller` `106.0.0`，`cattle-system`）与内部安装接口；`kcloude-cluster` `upgradeKubernetesAction` 在缺 `plans.upgrade.cattle.io` CRD 时检查 Feature 后自动安装并重试，新增单测。运行时在 Docker Desktop 安装成功，`cattle-system/system-upgrade-controller` Ready 1/1、CRD 存在。
- **Gatekeeper v1beta1 模板摘要修复**：`gatekeeperTemplateSummary` 兼容 `spec.crd.spec.names.kind` 与 `targets[].rego`（并保留旧 `spec.target` 兼容），修复前端 Constraint 表单模板类型为空的问题；新增单测并运行时验证模板列表显示 `constraints.gatekeeper.sh/K8sRequiredLabels` 等。
- **多实例 Helm 操作队列**：`kcloude-workload` Helm 操作支持原子 `Pending -> Running` claim、心跳（2 分钟失联恢复）与 worker 标识，启动/定时恢复仅清理失联 Running 并重新入队 Pending；新增心跳单测，单实例运行时正常，双实例运行时未验收。
- **P10 前端浏览器验收**：无头浏览器验证 Monitoring「配置」弹窗打开与字段展示、Istio VirtualService/DestinationRule 创建与删除（RowActions 删除）、Gatekeeper ConstraintTemplate 列表/创建弹窗与 Constraint 创建/删除；验证 `StatusTag`/表格无页面错误。集群工具安装/升级/卸载/删除 CRD/打开 UI 按钮未逐项点击，继续记录在 PENDING。
- **清理**：测试期间临时安装/配置与测试资源按 PENDING 记录保留或清理；管理员凭据文件未打印。
