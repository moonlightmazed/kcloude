# 阶段 0 修复记录

本次已落地：

1. **安全授权与令牌**
   - 网关新增角色授权中间件 `services/gateway/cmd/server/authorize.go`：管理员全权限；developer 可写常规业务模块；其他角色只读；只读动作 POST（yaml/logs/events/terminal/diff/values/history/test/report/related-logs/tls/selfcheck）允许所有登录用户；用户/角色/系统设置/开放 API/集群导入仅管理员可写。
   - JWT 增加 `tokenVersion`；禁用用户、重置密码、个人改密时自增版本；`VerifyToken` 每次结合数据库检查用户状态、当前角色和令牌版本，禁用账号/旧令牌立即失效。
   - 登录成功/失败写入审计日志，登录成功更新 `lastLogin`。
   - `APP_ENV=prod` 时强制要求自定义 `JWT_SECRET`。
   - 服务间新增共享令牌 `X-Internal-Token`（`INTERNAL_TOKEN`，默认仅用于本地开发），网关转发与聚合调用均携带；各服务拒绝无令牌访问（`/healthz` 豁免）。
   - 用户创建/更新增加用户名唯一性校验、密码必填与最小长度校验；禁止客户端直接写入 `passwordHash`；移除重置密码默认弱口令。
   - 系统命名空间的创建/更新/写动作统一在后端拒绝（只读动作除外）。

2. **SSRF 与伪造响应**
   - 新增 `packages/common/netguard`：校验 HTTP(S) URL、拒绝环回/私有/链路本地等地址，并在拨号阶段再次校验实际 IP；用于 Webhook 测试、通知 Webhook 测试与网关 Webhook 投递（可通过 `ALLOW_PRIVATE_WEBHOOKS=1` 仅本地联调放开）。
   - 通知测试改为真实发送：Webhook 渠道实际 POST 并在成功后才记录“成功”；未接入的邮件/短信/企业微信返回 501，不再伪造成功。
   - 开放 API Token 创建/吊销在真实鉴权接入前返回 501，不再生成不可用伪 Token。
   - 安全检查扫描在真实检查能力接入前返回 501，不再只更新时间戳。

3. **超时与上下文**
   - 网关 HTTP 客户端移除全局 5 秒硬超时，按请求类型设置：GET 15s、写操作 60s、集群 kubeconfig 导入 10 分钟。
   - cluster 模块的 `runKubectl` 与相关同步函数改为透传请求上下文，客户端断开/超时会取消 kubectl 子进程。

4. **通用 CRUD 修复**
   - 关键字搜索改为使用资源声明的 `Search` 白名单字段（JSON 提取 + 参数化 LIKE），不再对整行 JSON 做 `CAST ... LIKE`，并排除 `Hidden` 字段。
   - 服务默认启用 Hertz recovery、读/写/空闲超时与 4MB 请求体上限。
   - 前端 `listResource` 透传 `AbortSignal`；登录页演示密码提示仅开发模式显示。

5. **仓库清理**
   - 删除 73 个空 `doc.go` 占位文件与空目录，清理 `packages/api/internal/conf/config.go`、`backend/common` 空目录与各模块根目录误生成的 `server` 编译产物。
   - 修复 `scripts/build-all.sh`：编译产物输出到临时目录，避免 `go build ./...` 在模块根目录残留 `server` 二进制；`.gitignore` 增加 `kcloude-*/server`。
   - 新增公共库单元测试（`netguard`、JWT、生产密钥校验）。

尚未完成（后续阶段）：K8s client-go 重构与 kubeconfig 持久化、跨模块同步改造、真实日志/告警/HPA/备份/交付/计费等业务、前端分页与集群切换等，见 `docs/AUDIT_REPORT.md`。
