# 阶段 1 进度记录

本次已落地（统一 K8s 客户端与多集群链路）：

1. **公共 K8s 客户端层 `packages/common/k8s`**
   - 新增基于 `client-go v0.37.0` 的 `Clients`（typed `kubernetes.Interface` + `dynamic.Interface`），按集群/上下文构建客户端，并包含 kubeconfig 解析与上下文校验（上下文不存在直接报错，避免操作错集群）。
   - 新增 kubeconfig 加密/解密（AES-256-GCM，`KUBECONFIG_ENC_KEY`，未配置时派生自 `JWT_SECRET`）。
   - 新增通过 cluster 服务内部接口 `/internal/kubeconfig` 获取集群凭据的 `FetchClusterKubeconfig` / `ClientsForCluster`；未导入集群时回退本机 `KUBECONFIG`（按上下文名选择）。
   - 新增 `ListTyped` 泛型动态列表辅助函数与单元测试。

2. **集群导入与同步改造**
   - 导入集群时将 kubeconfig 加密保存到 `cluster_clusters`（`kubeconfigEnc`，列表/详情/YAML 均隐藏），不再使用临时文件；集群服务本身的 Kubernetes 访问全部改为 dynamic client，移除 kubectl 依赖。
   - `syncTable` 改为按 `namespace/name` 幂等 upsert：已有记录原地更新并保留平台扩展字段（如 Deployment/HPA 的 `metrics`），新 synced 记录标记 `source=k8s`，仅清理来源为 k8s 且已从集群消失的记录；导入不再全表删除重建。
   - 补全 NetworkPolicy、VolumeSnapshot 同步（VolumeSnapshot 缺少 CRD 时跳过而非中断导入）。
   - 删除集群时级联清理该集群的节点、运维记录及各模块同步数据；缓存失效列表同步补全。
   - 集群列表页移除“新建集群”假创建入口，仅保留“接入已有集群”。

3. **工作负载服务真实 K8s 操作**
   - Deployment：创建/删除/扩缩容/重启/回滚（基于 ReplicaSet 历史模板）/更新镜像改为 client-go；修复状态判定（缩容到 0 不再标记 Degraded，增加 Available/ProgressDeadlineExceeded 判定）。
   - Pod：删除、重启（删除触发控制器重建）、日志（真实 Pod logs）、事件（真实 Event 列表）改为 client-go；终端接口明确返回不支持，不再输出伪造 root shell。
   - StatefulSet / DaemonSet：创建/删除/扩缩容/滚动重启接入 client-go。
   - Job / CronJob：创建/删除/日志/重新执行/手动触发/暂停恢复接入 client-go；前端 Job/CronJob 创建表单增加镜像字段。
   - 命名空间接口支持 `?cluster=` 参数，从目标集群读取。

4. **网络 / 配置 / 存储模块真实 K8s 写操作**
   - Network：Service（ClusterIP/NodePort/LoadBalancer/Headless、端口/选择器解析）、Ingress（域名/后端/TLS 开关）、NetworkPolicy 的创建/删除接入 client-go；控制器聚合接口保留 DB 读取。
   - Config：ConfigMap、Secret 创建/删除接入 client-go（支持 data 字段写入，Secret 值不再丢弃）；HPA 仍为策略模型（待阶段 2 接真实指标）。
   - Storage：PVC 创建/删除与扩容、StorageClass 创建/删除与真实设默认（同步更新集群内注解与本地表）、VolumeSnapshot 创建/删除（缺失 CRD 时返回明确错误）；快照恢复返回未实现提示，不再伪造成功。
   - 集群：selfcheck 改为真实检查节点 Ready 状态并回写集群状态；节点 cordon/uncordon/drain 改为真实操作（drain 保留 DaemonSet/静态 Pod）；升级动作返回明确不支持说明，前端移除“升级集群”“扩容节点”“新建集群”等假入口。

尚未完成（阶段 1 剩余 / 阶段 2）：helm-apps 真实操作、observability 日志/告警链路、HPA 真实指标、备份/巡检/交付/计费/系统通知与 API Token 等业务、前端 ServerTable 分页与全局集群切换等。
