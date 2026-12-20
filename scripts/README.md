# scripts

- `build-all.sh`：逐个模块执行 `go build ./...`（根目录 `make build`）。
- `test-all.sh`：逐个模块执行 `go test ./...`（根目录 `make test`）。
- `start-all.sh`：检查 / 拉起 Docker 中间件，编译并以后台 screen 会话启动后端与前端（本地开发）。

阶段 0 已完成仓库清理与安全收口，详见 `docs/AUDIT_REPORT.md` 与 `docs/PHASE0_FIXES.md`。
