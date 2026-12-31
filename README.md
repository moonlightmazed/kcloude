# KubeMan / Kcloude

Kubernetes 多集群管理平台。后端是 Go（Hertz + Kitex），前端是 React + Vite，功能大致按 Rancher v2.11 那套来做：集群接入和供给、工作负载/Helm、网络、存储、配置、可观测性、RBAC 和审计。

仓库用 Go workspace 管理，前端、后端服务、公共包和部署文件分开放。

## 目录

```text
apps/web              React + Vite 控制台
services/             后端服务，每个服务一个 Go module
  gateway             网关：登录、鉴权、代理、总览、审计
  auth                用户、角色、RBAC、认证源、审计
  cluster             集群、节点、Agent 隧道、kubeconfig
  workload            工作负载、Helm、Catalog、集群工具
  network             网络、Ingress、Istio
  storage             存储卷、StorageClass、快照
  config              ConfigMap、Secret、HPA、Gatekeeper
  observability       监控、日志、告警、事件
  ops                 备份恢复、CIS 扫描、巡检
  delivery            应用交付和发布
  operation           成本、账单、工单
  system              设置、Feature、Token、通知
  fleet               Fleet 多集群 GitOps
  provisioning        RKE2/K3s、模板、机器、托管集群
  agent               集群内 Agent
packages/
  common              公共库（config、db、cache、mq、crud、k8s 等）
  api                 Thrift IDL 和 Kitex 生成代码
deploy/
  docker-compose.yml  本地 MySQL / Redis / Kafka / Elasticsearch
  mysql/              初始化 SQL 和阶段迁移
  scripts/            gen-seed、密码哈希、ES 导入
scripts/              build-all / test-all / start-all
docs/                 架构、设计、验收记录
```

## 本地启动

需要 Go 1.26+、Node 20+、Docker。

```bash
cp .env.example .env
docker compose -f deploy/docker-compose.yml up -d
make dev
```

`make dev` 会检查容器、编译 14 个后端服务，然后用 screen 拉起后端和前端。日志在 `/tmp/kcloude-logs/`，文件名就是服务名；第一次启动的管理员密码在 `auth.log` 里，也可以在启动前用 `ADMIN_PASSWORD` 指定。

启动后前端在 http://127.0.0.1:5173，网关在 http://127.0.0.1:8080。本地不想登管理员的话，登录页底部有游客账号 `guest` / `admin12345`。

只起中间件用 `make infra`。停服务：

```bash
screen -S kcloude-backend -X quit
screen -S kcloude-web -X quit
```

## 常用命令

```bash
make build      # 编译 services/* 和 packages/*
make test       # 跑全部 Go 测试
make dev        # 起本地基础设施、后端和前端
make infra      # 只起中间件
make tidy       # go work sync
```

前端单独开发：

```bash
cd apps/web
npm install
npm run dev
npm run build
```

表结构不要手改 `deploy/mysql/init/01_schema.sql`，改 `deploy/scripts/gen-seed.mjs` 之后重新生成：

```bash
node deploy/scripts/gen-seed.mjs
```

已有数据库的升级脚本在 `deploy/mysql/migrations/`。

## 文档

- 架构和后端说明：[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)
- 待验收清单：[docs/PENDING_ACCEPTANCE.md](docs/PENDING_ACCEPTANCE.md)
- Rancher 能力差距分析：[docs/RANCHER_FEATURE_GAP_ANALYSIS.md](docs/RANCHER_FEATURE_GAP_ANALYSIS.md)
- P7–P10 设计与实施记录：`docs/P7_*`、`docs/P8_*`、`docs/P9_*`、`docs/P10_*`
