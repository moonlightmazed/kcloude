# KubeMan / Kcloude

Kubernetes 多集群管理平台：Go 微服务后端 + React/Vite 控制台，对齐 Rancher v2.11 主要能力（集群管理、供给、工作负载、网络、存储、可观测性、RBAC、审计与运维）。

## 目录结构

```text
.
├── apps/
│   └── web/                 React + Vite 前端控制台
├── services/                可独立部署的后端服务（每个服务一个 Go module）
│   ├── gateway/             网关：登录、鉴权、授权、代理、总览、审计
│   ├── auth/                安全服务：用户、角色、RBAC、审计、认证源
│   ├── cluster/             集群、节点、Agent 隧道、kubeconfig
│   ├── workload/            工作负载、Helm、Catalog、集群工具
│   ├── network/             网络、Ingress、Istio 资源
│   ├── storage/             存储卷、StorageClass、快照、PV
│   ├── config/              ConfigMap、Secret、HPA、Gatekeeper
│   ├── observability/       监控、日志、告警、事件中心
│   ├── ops/                 备份恢复、CIS 扫描、巡检
│   ├── delivery/            应用交付与发布
│   ├── operation/           成本、账单、工单
│   ├── system/              系统设置、Feature、Token、通知
│   ├── fleet/               Fleet 多集群 GitOps
│   ├── provisioning/        RKE2/K3s 供给、模板、机器、托管集群
│   └── agent/               集群内 Agent
├── packages/
│   ├── common/              公共库（配置、DB、缓存、MQ、CRUD、K8s 客户端等）
│   └── api/                 Thrift IDL 与 Kitex 生成代码
├── deploy/
│   ├── docker-compose.yml   本地 MySQL / Redis / Kafka / Elasticsearch
│   ├── mysql/init/          初始化 SQL
│   ├── mysql/migrations/    数据库迁移
│   ├── scripts/             种子生成、密码哈希、ES 导入脚本
│   └── Dockerfile.template  服务镜像模板
├── scripts/                 构建、测试、本地启动脚本
├── docs/                    架构、设计、验收与实施记录
├── go.work                  多模块 Go 工作区
├── Makefile
└── .env.example
```

## 快速开始

前置：Go 1.26+、Node 20+、Docker。

```bash
cp .env.example .env
docker compose -f deploy/docker-compose.yml up -d
make dev
```

启动完成后：

- 前端：http://127.0.0.1:5173
- 网关 API：http://127.0.0.1:8080
- 游客体验账号：`guest` / `admin12345`（登录页底部可直接填入）

## 常用命令

```bash
make build      # 编译 services/* 与 packages/*
make test       # 运行全部 Go 模块测试
make dev        # 启动本地基础设施、后端与前端
make infra      # 仅启动本地中间件
make tidy       # go work sync
```

前端单独开发：

```bash
cd apps/web
npm install
npm run dev
npm run build
```

数据库初始化与迁移脚本位于 `deploy/mysql/`，生成脚本：

```bash
node deploy/scripts/gen-seed.mjs
go run deploy/scripts/hash-password.go <password>
```

## 文档

- 架构与后端说明：[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)
- 待验收清单：[docs/PENDING_ACCEPTANCE.md](docs/PENDING_ACCEPTANCE.md)
- Rancher 能力差距分析：[docs/RANCHER_FEATURE_GAP_ANALYSIS.md](docs/RANCHER_FEATURE_GAP_ANALYSIS.md)
- P7–P10 设计与实施记录：`docs/P7_*`、`docs/P8_*`、`docs/P9_*`、`docs/P10_*`
