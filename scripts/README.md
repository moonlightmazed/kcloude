# scripts

- `build-all.sh`：遍历 `services/*` 与 `packages/*` 执行 `go build ./...`（根目录 `make build`）。
- `test-all.sh`：遍历 `services/*` 与 `packages/*` 执行 `go test ./...`（根目录 `make test`）。
- `go test ./cmd/server -run TestRancherProvidersEndToEnd`（在 `services/auth/` 下，设置 `KCLOUDE_E2E_MYSQL_DSN` 指向专用测试库）：运行 15 个认证 Provider 的本地 IdP 端到端测试。
- `start-all.sh`：检查 / 拉起 Docker 中间件，编译 `services/*` 并以后台 screen 会话启动后端与 `apps/web` 前端（根目录 `make dev`）。
- 已有库升级 P4b：执行 `deploy/mysql/migrations/20261228_p4b.sql`（新增 `fleet_cleanup_tasks`、删除 `delivery_gitops_apps`）。
- 已有库升级 P6：执行 `deploy/mysql/migrations/20261228_p6.sql`（新增平台备份、CIS 扫描、PSA 模板表，删除 `security_checks`、`ops_inspections`）。
- 已有库升级 P7：执行 `deploy/mysql/migrations/20261229_p7.sql`（新增 `system_features`、`system_notifications`、`security_user_preferences`、`security_user_attributes`，清理旧设置键与下线角色）。
- 已有库升级 P8：执行 `deploy/mysql/migrations/20261230_p8.sql`（新增 12 张 `provisioning_*` 表，并将 `provisioningv2` / `rke2` 默认 Feature 置为 true）。
- 已有库升级 P9：执行 `deploy/mysql/migrations/20261231_p9.sql`（新增 `provisioning_kontainer_drivers` 表与 `aks-refresh` / `eks-refresh` / `gke-refresh` 设置）。
- 已有库升级 P10：执行 `deploy/mysql/migrations/20261231_p10.sql`（将 Feature `istio-virtual-service-ui` 的 value/default 置为 true；无新表）。
- P6 本地验收启动示例：`GATEWAY_LISTEN=0.0.0.0:8080 ALLOW_PRIVATE_WEBHOOKS=1 BACKUP_MANAGEMENT_CLUSTER=orbstack BACKUP_DIR=/tmp/kcloude-backups CIS_CHART_BASE_URL=http://127.0.0.1:18080/assets CIS_CHART_VERSION=106.9.0+up8.11.0 bash scripts/start-all.sh`（CIS chart 镜像地址按实际环境替换）。P6 验收已覆盖真实 MinIO、k3d/k3s CIS、CSI hostpath VolumeSnapshot、全量恢复与证书到期 Webhook 通知，验收资源已清理。

- P7 验收启动示例：同 P6 启动命令即可；审计文件默认 `/tmp/kcloude-audit/audit.log`（可用 `AUDIT_LOG_FILE` 覆盖）。
- P8 验收启动示例：同 P7 启动命令；供给服务默认监听 9013，`PROVISIONING_LISTEN` 可覆盖，KDM 离线兜底无需额外配置。
- P10 验收启动示例：同 P9 启动命令；集群工具 chart 默认从 `https://charts.rancher.io/assets` 下载，可用 `CLUSTER_TOOL_CHART_BASE_URL` / `OBSERVABILITY_CHART_BASE_URL` 指向离线镜像；`OBSERVABILITY_KUBECTL_REPOSITORY` / `OBSERVABILITY_KUBECTL_TAG` 可覆盖 chart 内 kubectl hook 镜像（Docker Desktop K8s 1.36 实测 `rancher/kubectl` + `v1.33.9` 可用）；`LOGGING_KAFKA_BROKERS` 设置后安装 Logging 自动创建 Kafka 流水线。
- P9 验收启动示例：同 P8 启动命令；托管集群使用模拟云时给 `services/provisioning` 设置 `AKS_API_BASE_URL` / `AZURE_AUTH_BASE_URL` / `EKS_API_BASE_URL` / `GKE_API_BASE_URL` / `GKE_AUTH_BASE_URL` 指向模拟云端点，`PROVISIONING_RETRY_BASE` 可缩短重试退避（默认 2s，最多 3 次）；`aks-refresh` / `eks-refresh` / `gke-refresh` 默认 300 秒，0 关闭周期刷新。

阶段 0 已完成仓库清理与安全收口，详见 `docs/AUDIT_REPORT.md` 与 `docs/PHASE0_FIXES.md`。
