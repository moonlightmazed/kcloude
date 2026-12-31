# deploy

部署与基础设施配置目录：

- `docker-compose.yml`：本地 MySQL / Redis / Kafka / Elasticsearch 中间件。
- `mysql/init/`：自动生成的建表与最小初始化 SQL（`01_schema.sql`、`02_seed.sql`）。
- `mysql/migrations/`：按阶段追加的数据库迁移脚本。
- `scripts/gen-seed.mjs`：生成 `mysql/init/` 下 SQL 的脚本。
- `scripts/hash-password.go`：生成 bcrypt 密码哈希。
- `scripts/seed-es.go`：将 MySQL 日志导入 Elasticsearch 的本地验证脚本。
- `Dockerfile.template`：服务镜像 Dockerfile 模板（构建上下文为仓库根目录）。

常用命令：

```bash
docker compose -f deploy/docker-compose.yml up -d
node deploy/scripts/gen-seed.mjs
go run deploy/scripts/hash-password.go <password>
go run deploy/scripts/seed-es.go
```
