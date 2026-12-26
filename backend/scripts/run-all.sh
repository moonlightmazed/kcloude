#!/usr/bin/env bash
# 一键编译并启动全部后端模块（12 个业务服务 + 1 个网关），Ctrl+C 全部停止。
# 用法：在 backend 目录执行 bash scripts/run-all.sh
set -euo pipefail
cd "$(dirname "$0")/.."

mkdir -p bin logs
echo "[1/3] 编译所有模块..."
(cd ../kcloude-auth && go build -o ../backend/bin/auth ./cmd/server)
(cd ../kcloude-config && go build -o ../backend/bin/config ./cmd/server)
(cd ../kcloude-cluster && go build -o ../backend/bin/cluster ./cmd/server)
(cd ../kcloude-workload && go build -o ../backend/bin/workload ./cmd/server)
(cd ../kcloude-network && go build -o ../backend/bin/network ./cmd/server)
(cd ../kcloude-storage && go build -o ../backend/bin/storage ./cmd/server)
(cd ../kcloude-observability && go build -o ../backend/bin/observability ./cmd/server)
(cd ../kcloude-ops && go build -o ../backend/bin/ops ./cmd/server)
(cd ../kcloude-delivery && go build -o ../backend/bin/delivery ./cmd/server)
(cd ../kcloude-operation && go build -o ../backend/bin/operation ./cmd/server)
(cd ../kcloude-system && go build -o ../backend/bin/system ./cmd/server)
(cd ../kcloude-fleet && go build -o ../backend/bin/fleet ./cmd/server)
(cd ../kcloude-gateway && go build -o ../backend/bin/gateway ./cmd/server)

PIDS=()
cleanup() {
  echo ""
  echo "停止后端进程..."
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
  wait 2>/dev/null || true
}
trap cleanup EXIT INT TERM

echo "[2/3] 启动系统服务..."
"./bin/system" > "logs/system.log" 2>&1 &
PIDS+=($!)

echo "[2.4/3] 启动集群服务..."
"./bin/cluster" > "logs/cluster.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[2.35/3] 启动工作负载服务..."
"./bin/workload" > "logs/workload.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[2.32/3] 启动网络服务..."
"./bin/network" > "logs/network.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[2.31/3] 启动存储服务..."
"./bin/storage" > "logs/storage.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[2.30/3] 启动可观测性服务..."
"./bin/observability" > "logs/observability.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[2.29/3] 启动运维服务..."
"./bin/ops" > "logs/ops.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[2.28/3] 启动交付服务..."
"./bin/delivery" > "logs/delivery.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[2.275/3] 启动 Fleet 服务..."
"./bin/fleet" > "logs/fleet.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[2.27/3] 启动运营服务..."
"./bin/operation" > "logs/operation.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[2.5/3] 启动安全服务..."
"./bin/auth" > "logs/auth.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[2.6/3] 启动配置服务..."
"./bin/config" > "logs/config.log" 2>&1 &
PIDS+=($!)
sleep 1

echo "[3/3] 启动网关..."
"./bin/gateway" > logs/gateway.log 2>&1 &
PIDS+=($!)

echo "已启动。日志目录: $(pwd)/logs"
echo "网关: http://127.0.0.1:8080  健康检查: curl http://127.0.0.1:8080/healthz"
wait
