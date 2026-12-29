# P7 Rancher 设置键逐项定级

> 依据 `docs/RANCHER_FEATURE_GAP_ANALYSIS.md` 附录 A（Rancher v2.11.0 `pkg/settings` 设置键）与 `kcloude-system/cmd/server/settings_registry.go` 生成。

- Rancher 附录键数量：155；Kcloude 注册表键数量：81；其中 Rancher 同名实现：51。
- 分级：`实现` = 已在注册表登记并有校验/消费方；`自有保留` = Kcloude 自有设置；`不纳入` = Rancher 专属/无对应物/当前无消费方，不保留假设置。
- 默认值与校验统一由 `settings_registry.go` 提供；`PUT /api/system/settings/:key` 对未登记键拒绝。

## 已实现与自有保留键

| 设置键 | 分类 | 消费方 | 说明 |
|---|---|---|---|
| `platformName` | basic | kcloude-web（AppLayout / Login / Settings） | 平台名称 |
| `defaultCluster` | basic | kcloude-web 运行偏好 / cluster 选择 | 默认集群 |
| `sessionTimeout` | basic | kcloude-auth / kcloude-system / gateway | 会话超时（自有设置） |
| `auditRetention` | basic | gateway 审计中间件 / auth 审计落库与转发 | 审计日志留存期 |
| `autoRefresh` | basic | kcloude-web 运行偏好 / cluster 选择 | 自动刷新 |
| `passwordPolicy` | auth | kcloude-auth / kcloude-system / gateway | 密码策略 |
| `password-min-length` | auth | kcloude-auth / kcloude-system / gateway | Rancher 密码最小长度 |
| `mfa` | auth | kcloude-auth / kcloude-system / gateway | 是否强制 MFA |
| `no-default-admin` | auth | kcloude-auth / kcloude-system / gateway | 非空时启动不创建内置 admin |
| `first-login` | auth | kcloude-auth / kcloude-system / gateway | 首次登录引导 |
| `user-last-login-default` | auth | kcloude-auth / kcloude-system / gateway | 用户缺少 lastLogin 时的默认值 |
| `disable-inactive-user-after` | auth | kcloude-system 设置服务（登记与校验） | 不活跃多少天后禁用（0 关闭） |
| `delete-inactive-user-after` | auth | kcloude-system 设置服务（登记与校验） | 不活跃多少天后删除（0 关闭） |
| `user-retention-cron` | auth | kcloude-auth / kcloude-system / gateway | 不活跃用户清理 cron |
| `user-retention-dry-run` | auth | kcloude-auth / kcloude-system / gateway | 不活跃用户清理仅报告 |
| `auth-token-max-ttl-minutes` | auth | kcloude-auth / kcloude-system / gateway | API Token 最大 TTL（分钟） |
| `auth-user-session-ttl-minutes` | auth | kcloude-auth / kcloude-system / gateway | 用户会话 TTL（分钟） |
| `auth-user-session-idle-ttl-minutes` | auth | kcloude-auth / kcloude-system / gateway | 用户会话空闲 TTL（分钟） |
| `kubeconfig-default-token-ttl-minutes` | auth | kcloude-auth / kcloude-system / gateway | kubeconfig Token 默认 TTL（分钟） |
| `kubeconfig-generate-token` | auth | kcloude-auth / kcloude-system / gateway | 生成 kubeconfig 时内嵌 Token |
| `auth-user-info-max-age-seconds` | auth | kcloude-auth / kcloude-system / gateway | 用户属性最大缓存秒数 |
| `auth-user-info-resync-cron` | auth | kcloude-auth / kcloude-system / gateway | 用户属性重新同步 cron |
| `auth-user-info-endpoint` | auth | kcloude-auth / kcloude-system / gateway | 用户属性同步端点 |
| `server-url` | system | kcloude-system 设置服务（登记与校验） | 平台外部访问地址 |
| `system-default-registry` | system | cluster Agent manifest / 节点与集群工具镜像 | 默认镜像仓库前缀 |
| `agent-image` | agent | cluster Agent manifest / 节点与集群工具镜像 | Agent 镜像 |
| `agent-image-pull-policy` | agent | cluster Agent manifest / 节点与集群工具镜像 | Agent 镜像拉取策略 |
| `agent-tls-mode` | agent | cluster Agent manifest / 节点与集群工具镜像 | Agent TLS 模式 |
| `cacerts` | agent | cluster Agent manifest / 节点与集群工具镜像 | Agent 自定义 CA 证书 |
| `cluster-agent-default-affinity` | agent | cluster Agent manifest / 节点与集群工具镜像 | 集群 Agent 默认亲和性 |
| `cluster-agent-default-priority-class` | agent | cluster Agent manifest / 节点与集群工具镜像 | 集群 Agent 默认 PriorityClass |
| `cluster-agent-default-pod-disruption-budget` | agent | cluster Agent manifest / 节点与集群工具镜像 | 集群 Agent 默认 PDB |
| `rke-metadata-config` | provisioning | cluster / workload / fleet / ops 配置消费 | RKE 元数据配置 |
| `kdm-branch` | provisioning | cluster / workload / fleet / ops 配置消费 | KDM 分支 |
| `rke2-default-version` | provisioning | cluster / workload / fleet / ops 配置消费 | RKE2 默认版本 |
| `k3s-default-version` | provisioning | cluster / workload / fleet / ops 配置消费 | K3s 默认版本 |
| `chart-default-repo-url` | provisioning | cluster / workload / fleet / ops 配置消费 | 默认 chart 仓库地址 |
| `partner-chart-default-repo-url` | provisioning | cluster / workload / fleet / ops 配置消费 | Partner chart 仓库地址 |
| `rke2-chart-default-repo-url` | provisioning | cluster / workload / fleet / ops 配置消费 | RKE2 chart 仓库地址 |
| `chart-default-refresh` | provisioning | cluster / workload / fleet / ops 配置消费 | 默认 chart 仓库刷新秒数 |
| `partner-chart-default-refresh` | provisioning | cluster / workload / fleet / ops 配置消费 | Partner chart 刷新秒数 |
| `rke2-chart-default-refresh` | provisioning | cluster / workload / fleet / ops 配置消费 | RKE2 chart 刷新秒数 |
| `cluster-template-enforcement` | provisioning | cluster / workload / fleet / ops 配置消费 | 强制集群模板 |
| `fleet-default-workspace-name` | provisioning | cluster / workload / fleet / ops 配置消费 | Fleet 默认 Workspace |
| `helm-max-history` | provisioning | cluster / workload / fleet / ops 配置消费 | Helm 最大历史版本数 |
| `ingress-ip-domain` | provisioning | cluster / workload / fleet / ops 配置消费 | Ingress 自动域名后缀 |
| `install-uuid` | system | cluster / workload / fleet / ops 配置消费 | 安装 UUID |
| `system-managed-charts-operation-timeout` | provisioning | cluster / workload / fleet / ops 配置消费 | 系统 chart 操作超时 |
| `system-feature-chart-refresh-seconds` | provisioning | cluster / workload / fleet / ops 配置消费 | 系统 chart 刷新秒数 |
| `machine-provision-image` | provisioning | cluster Agent manifest / 节点与集群工具镜像 | 节点供给镜像 |
| `machine-provision-image-pull-policy` | provisioning | cluster Agent manifest / 节点与集群工具镜像 | 节点供给镜像拉取策略 |
| `system-agent-image` | agent | cluster Agent manifest / 节点与集群工具镜像 | system-agent 镜像 |
| `system-agent-token-ttl` | agent | cluster Agent manifest / 节点与集群工具镜像 | system-agent Token TTL |
| `wins-agent-image` | agent | cluster Agent manifest / 节点与集群工具镜像 | wins-agent 镜像 |
| `csi-proxy-agent-image` | agent | cluster Agent manifest / 节点与集群工具镜像 | csi-proxy-agent 镜像 |
| `s3-bucket-check-timeout` | provisioning | cluster / workload / fleet / ops 配置消费 | S3 桶检查超时 |
| `imported-cluster-version-management` | provisioning | cluster / workload / fleet / ops 配置消费 | 导入集群版本管理 |
| `rotate-certs-if-expiring-in-days` | provisioning | cluster / workload / fleet / ops 配置消费 | 证书临期轮换天数 |
| `authorization-cache-ttl-seconds` | auth | auth RBAC 缓存（配置登记） | 授权缓存秒数 |
| `authorization-deny-cache-ttl-seconds` | auth | auth RBAC 缓存（配置登记） | 拒绝授权缓存秒数 |
| `audit-log-level` | audit | gateway 审计中间件 / auth 审计落库与转发 | 审计日志级别 0-3 |
| `audit-log-maxage` | audit | gateway 审计中间件 / auth 审计落库与转发 | 审计文件保留天数 |
| `audit-log-maxbackup` | audit | gateway 审计中间件 / auth 审计落库与转发 | 审计文件保留份数 |
| `audit-log-maxsize` | audit | gateway 审计中间件 / auth 审计落库与转发 | 审计文件大小 MB |
| `auditForward` | audit | gateway 审计中间件 / auth 审计落库与转发 | 审计转发开关 |
| `auditForwardType` | audit | gateway 审计中间件 / auth 审计落库与转发 | 审计转发类型 |
| `auditForwardUrl` | audit | gateway 审计中间件 / auth 审计落库与转发 | 审计转发地址 |
| `webhookUrl` | notify | system 通知 / gateway Webhook | 旧 Webhook 地址 |
| `notifyChannels` | notify | system 通知 / gateway Webhook | 通知渠道 |
| `ui-brand` | ui | kcloude-web（AppLayout / Login / Settings） | 品牌名称 |
| `ui-pl` | ui | kcloude-web（AppLayout / Login / Settings） | 产品线 |
| `ui-banners` | ui | kcloude-web（AppLayout / Login / Settings） | 横幅配置 |
| `ui-banner-header` | ui | kcloude-web（AppLayout / Login / Settings） | 顶部横幅 |
| `ui-banner-footer` | ui | kcloude-web（AppLayout / Login / Settings） | 底部横幅 |
| `ui-login-consent` | ui | kcloude-web（AppLayout / Login / Settings） | 登录页声明 |
| `ui-custom-links` | ui | kcloude-web（AppLayout / Login / Settings） | 自定义链接 |
| `ui-logo-light` | ui | kcloude-web（AppLayout / Login / Settings） | 浅色 Logo |
| `ui-logo-dark` | ui | kcloude-web（AppLayout / Login / Settings） | 深色 Logo |
| `ui-theme` | ui | kcloude-web（AppLayout / Login / Settings） | UI 主题 |
| `ui-offline-preferred` | ui | kcloude-web（AppLayout / Login / Settings） | 离线优先 |
| `provisioningv2-fleet-workspace-back-population` | provisioning | cluster / workload / fleet / ops 配置消费 | Fleet Workspace 回填 Feature |

## Rancher 156 键逐项定级

| 设置键 | 定级 | 说明 |
|---|---|---|
| `agent-image` | 实现 | 见上表消费方 |
| `agent-rollout-timeout` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `agent-rollout-wait` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `agent-tls-mode` | 实现 | 见上表消费方 |
| `auth-image` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `authorization-cache-ttl-seconds` | 实现 | 见上表消费方 |
| `authorization-deny-cache-ttl-seconds` | 实现 | 见上表消费方 |
| `azure-group-cache-size` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `cacerts` | 实现 | 见上表消费方 |
| `cli-url-darwin` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `cli-url-linux` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `cli-url-windows` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `cluster-controller-start-count` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `engine-install-url` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `engine-iso-url` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `engine-newest-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `engine-supported-range` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `first-login` | 实现 | 见上表消费方 |
| `global-registry-enabled` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `github-proxy-api-url` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `helm-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `helm-max-history` | 实现 | 见上表消费方 |
| `ingress-ip-domain` | 实现 | 见上表消费方 |
| `install-uuid` | 实现 | 见上表消费方 |
| `internal-server-url` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `internal-cacerts` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `is-rke` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `jailer-timeout` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `k8s-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `k8s-version-to-service-options` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `k8s-version-to-images` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `k8s-versions-current` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `k8s-versions-deprecated` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `kdm-branch` | 实现 | 见上表消费方 |
| `machine-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `namespace` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `password-min-length` | 实现 | 见上表消费方 |
| `peer-service` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `rke-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `rke-metadata-config` | 实现 | 见上表消费方 |
| `server-image` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `server-url` | 实现 | 见上表消费方 |
| `server-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `system-agent-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `wins-agent-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `csi-proxy-agent-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `csi-proxy-agent-url` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `system-agent-install-script` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `wins-agent-install-script` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `system-agent-installer-image` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `system-agent-upgrade-image` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `wins-agent-upgrade-image` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `system-namespaces` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `system-upgrade-controller-chart-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `tls-min-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `tls-ciphers` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `whitelist-domain` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `whitelist-envvars` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `auth-user-info-resync-cron` | 实现 | 见上表消费方 |
| `api-ui-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `rotate-certs-if-expiring-in-days` | 实现 | 见上表消费方 |
| `cluster-template-enforcement` | 实现 | 见上表消费方 |
| `initial-docker-root-dir` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `system-catalog` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `chart-default-branch` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `system-managed-charts-operation-timeout` | 实现 | 见上表消费方 |
| `fleet-default-workspace-name` | 实现 | 见上表消费方 |
| `shell-image` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ignore-node-name` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `no-default-admin` | 实现 | 见上表消费方 |
| `aks-refresh` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `eks-refresh-cron` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `eks-refresh` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `gke-refresh` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `hide-local-cluster` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `machine-provision-image` | 实现 | 见上表消费方 |
| `system-feature-chart-refresh-seconds` | 实现 | 见上表消费方 |
| `cluster-agent-default-affinity` | 实现 | 见上表消费方 |
| `fleet-agent-default-affinity` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `max-ui-plugin-file-byte-size` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `cluster-agent-default-priority-class` | 实现 | 见上表消费方 |
| `cluster-agent-default-pod-disruption-budget` | 实现 | 见上表消费方 |
| `rke2-default-version` | 实现 | 见上表消费方 |
| `k3s-default-version` | 实现 | 见上表消费方 |
| `auth-token-max-ttl-minutes` | 实现 | 见上表消费方 |
| `auth-user-info-max-age-seconds` | 实现 | 见上表消费方 |
| `auth-user-session-ttl-minutes` | 实现 | 见上表消费方 |
| `auth-user-session-idle-ttl-minutes` | 实现 | 见上表消费方 |
| `chart-default-url` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `disable-inactive-user-after` | 实现 | 见上表消费方 |
| `delete-inactive-user-after` | 实现 | 见上表消费方 |
| `user-retention-dry-run` | 实现 | 见上表消费方 |
| `user-last-login-default` | 实现 | 见上表消费方 |
| `user-retention-cron` | 实现 | 见上表消费方 |
| `config-map-name` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `csp-adapter-min-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `fleet-min-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `fleet-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `aks-operator-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `eks-operator-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `gke-operator-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `kubeconfig-default-token-ttl-minutes` | 实现 | 见上表消费方 |
| `kubeconfig-generate-token` | 实现 | 见上表消费方 |
| `partner-chart-default-branch` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `partner-chart-default-url` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `rancher-webhook-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `remodialer-proxy-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `rancher-provisioning-capi-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `rke2-chart-default-branch` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `rke2-chart-default-url` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `s3-bucket-check-timeout` | 实现 | 见上表消费方 |
| `system-default-registry` | 实现 | 见上表消费方 |
| `k3s-based-upgrader-uninstall-concurrency` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-banners` | 实现 | 见上表消费方 |
| `ui-brand` | 实现 | 见上表消费方 |
| `ui-community-links` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-custom-links` | 实现 | 见上表消费方 |
| `ui-dashboard-path` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-dashboard-index` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-dashboard-harvester-legacy-plugin` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-default-landing` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-favicon` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-feedback-form` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-index` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-issues` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-k8s-default-version-range` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-k8s-supported-versions-range` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-offline-preferred` | 实现 | 见上表消费方 |
| `ui-path` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-performance` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-pl` | 实现 | 见上表消费方 |
| `ui-primary-color` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-link-color` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-login-background-light` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-login-background-dark` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-banner-light` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-banner-dark` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-extensions` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-banner-header` | 实现 | 见上表消费方 |
| `ui-banner-footer` | 实现 | 见上表消费方 |
| `ui-banner-login-consent` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-preferred` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `skip-hosted-cluster-chart-installation` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `machine-provision-image-pull-policy` | 实现 | 见上表消费方 |
| `eula-agreed` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `display-add-extension-repos-banner` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `ui-logo-light` | 实现 | 见上表消费方 |
| `ui-logo-dark` | 实现 | 见上表消费方 |
| `ui-theme` | 实现 | 见上表消费方 |
| `cli-version` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `has-support` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `auth-password-requirements-description` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `api-host` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `unprivileged-jail-user` | 不纳入 | 当前无 Kcloude 消费方或对应物（Rancher 专属/UI/CLI/RKE1/Harvester/CSP/遥测等） |
| `imported-cluster-version-management` | 实现 | 见上表消费方 |

## 备注

- 附录 A 提取到 155 个键（与文档标注 156 的差异来自附录表格本身）；未登记键全部明确标为“不纳入”，不再以“存了没人用”的假设置保留。
- 6 个无消费方旧键 `oidc`、`oidcIssuer`、`ldap`、`saml`、`admission`、`apiTokens` 已从注册表、种子与启动数据中删除。
- 新增键的消费方与验收：`kcloude-system/cmd/server/settings_registry.go`、`kubeconfig_tokens.go`、`tokens.go`、`features.go`、`kcloude-auth/cmd/server/settings_client.go`、`kcloude-cluster/cmd/server/registration_routes.go`、`kcloude-gateway/cmd/server/audit.go`、`kcloude-common/auditlog`、`kcloude-web/src/layout/AppLayout.jsx`、`kcloude-web/src/pages/Login.jsx`。
