# scripts

- `build-all.sh`：逐个模块执行 `go build ./...`（根目录 `make build`）。
- `test-all.sh`：逐个模块执行 `go test ./...`（根目录 `make test`）。
- `go test ./cmd/server -run TestRancherProvidersEndToEnd`（在 `kcloude-auth/` 下，设置 `KCLOUDE_E2E_MYSQL_DSN` 指向专用测试库）：运行 15 个认证 Provider 的本地 IdP 端到端测试。
- `start-all.sh`：检查 / 拉起 Docker 中间件，编译并以后台 screen 会话启动后端与前端（本地开发）。
- 已有库升级 P4b：执行 `backend/deploy/mysql/migrations/20261228_p4b.sql`（新增 `fleet_cleanup_tasks`、删除 `delivery_gitops_apps`）。

阶段 0 已完成仓库清理与安全收口，详见 `docs/AUDIT_REPORT.md` 与 `docs/PHASE0_FIXES.md`。
