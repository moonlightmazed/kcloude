#!/usr/bin/env bash
# 一键启动 kcloude 全部服务：
#   1. 检查并拉起基础设施容器（MySQL / Redis / ES / Kafka）
#   2. 编译 14 个后端服务二进制
#   3. 通过 screen 守护会话启动后端（网关 8080 + 各模块 9001-9012 + Kitex RPC 8881）
#   4. 启动前端 Vite 开发服务器（5173）
#   5. 全量健康检查并输出结果
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN_DIR="/tmp/kcloude-bin"
LOG_DIR="/tmp/kcloude-logs"
SCREEN_BACKEND="kcloude-backend"
SCREEN_WEB="kcloude-web"

# 基础设施连接信息（与 docker-compose 端口映射一致）
export REDIS_ADDR="127.0.0.1:16379"
export ES_URL="http://127.0.0.1:19200"
export KAFKA_BROKERS="127.0.0.1:19092"

# 后端服务清单：模块名 = 二进制名
MODULES=(
  kcloude-auth
  kcloude-cluster
  kcloude-workload
  kcloude-network
  kcloude-storage
  kcloude-config
  kcloude-observability
  kcloude-ops
  kcloude-delivery
  kcloude-operation
  kcloude-system
  kcloude-fleet
  kcloude-provisioning
  kcloude-gateway
)

# 健康检查目标：端口:名称
HEALTH_TARGETS=(
  8080:gateway
  9001:cluster
  9002:workload
  9003:network
  9004:storage
  9005:config
  9006:security
  9007:observability
  9008:ops
  9009:delivery
  9010:operation
  9011:system
  9012:fleet
  9013:provisioning
)

log()  { echo "[start-all] $*"; }
fail() { echo "[start-all] ❌ $*" >&2; exit 1; }

# ============ 1. 基础设施检查 ============
check_port() {
  nc -z 127.0.0.1 "$1" >/dev/null 2>&1
}

log "检查基础设施..."
INFRA=(
  "13306:mysql(kcloudde-mysql)"
  "16379:redis(kcloudde-redis)"
  "19200:elasticsearch(kcloudde-es)"
  "19092:kafka(kcloudde-kafka)"
)
for item in "${INFRA[@]}"; do
  port="${item%%:*}"
  name="${item#*:}"
  if check_port "$port"; then
    log "  ✅ $name (端口 $port) 已就绪"
  else
    container="${name#*(}"; container="${container%%)*}"
    log "  ⚠️  $name 未就绪，尝试启动容器 $container ..."
    docker start "$container" >/dev/null 2>&1 || fail "$name (容器 $container) 启动失败，请先运行 docker compose up -d"
    # 等待容器就绪
    for _ in $(seq 1 30); do
      check_port "$port" && break
      sleep 1
    done
    check_port "$port" || fail "$name 启动后仍未监听端口 $port"
    log "  ✅ $name 已启动"
  fi
done

# ============ 2. 编译后端 ============
log "编译后端服务..."
mkdir -p "$BIN_DIR" "$LOG_DIR"
for m in "${MODULES[@]}"; do
  log "  build $m"
  (cd "$ROOT_DIR/$m" && go build -o "$BIN_DIR/$m" ./cmd/server) || fail "$m 编译失败"
done

# ============ 3. 清理旧进程并启动后端 ============
screen -S "$SCREEN_BACKEND" -X quit >/dev/null 2>&1 || true
screen -S "$SCREEN_WEB" -X quit >/dev/null 2>&1 || true
sleep 1

# 清理残留的旧服务进程，避免端口占用导致新进程 panic
log "清理残留旧进程..."
pkill -f "$BIN_DIR/" 2>/dev/null || true
lsof -ti :5173 2>/dev/null | xargs kill 2>/dev/null || true
for _ in $(seq 1 10); do
  pgrep -f "$BIN_DIR/" >/dev/null 2>&1 || break
  sleep 1
done
pgrep -f "$BIN_DIR/" >/dev/null 2>&1 && pkill -9 -f "$BIN_DIR/" 2>/dev/null || true
sleep 1

START_CMDS=""
for m in "${MODULES[@]}"; do
  START_CMDS+="$BIN_DIR/$m > $LOG_DIR/$m.log 2>&1 & "
done

log "启动 14 个后端服务（screen 会话: ${SCREEN_BACKEND}）..."
screen -dmS "$SCREEN_BACKEND" bash -c "$START_CMDS wait"

# ============ 4. 启动前端 ============
log "启动前端 Vite 开发服务器（screen 会话: ${SCREEN_WEB}）..."
if [ ! -d "$ROOT_DIR/kcloude-web/node_modules" ]; then
  log "  node_modules 缺失，执行 npm install ..."
  (cd "$ROOT_DIR/kcloude-web" && npm install) || fail "前端依赖安装失败"
fi
screen -dmS "$SCREEN_WEB" bash -c "cd $ROOT_DIR/kcloude-web && npm run dev > $LOG_DIR/vite.log 2>&1"

# ============ 5. 健康检查 ============
log "等待服务就绪并执行健康检查..."
FAILED=()
for _ in $(seq 1 30); do
  ALL_OK=1
  for item in "${HEALTH_TARGETS[@]}"; do
    port="${item%%:*}"
    check_port "$port" || ALL_OK=0
  done
  check_port 5173 || ALL_OK=0
  check_port 8881 || ALL_OK=0
  [ "$ALL_OK" = "1" ] && break
  sleep 1
done

echo ""
echo "==================== 启动结果 ===================="
for item in "${HEALTH_TARGETS[@]}"; do
  port="${item%%:*}"
  name="${item#*:}"
  body=$(curl -s -m 3 "http://127.0.0.1:${port}/healthz" 2>/dev/null || true)
  if [ -n "$body" ]; then
    printf "  ✅ %-14s http://127.0.0.1:%-5s (%s)\n" "$name" "$port" "$body"
  else
    printf "  ❌ %-14s http://127.0.0.1:%-5s (无响应)\n" "$name" "$port"
    FAILED+=("$name")
  fi
done

if nc -z 127.0.0.1 8881 >/dev/null 2>&1; then
  echo "  ✅ security-rpc  http://127.0.0.1:8881  (Kitex)"
else
  echo "  ❌ security-rpc  http://127.0.0.1:8881  (无响应)"
  FAILED+=("security-rpc")
fi

code=$(curl -s -m 3 -o /dev/null -w "%{http_code}" "http://127.0.0.1:5173/" 2>/dev/null || true)
if [ "$code" = "200" ]; then
  echo "  ✅ frontend      http://127.0.0.1:5173"
else
  echo "  ❌ frontend      http://127.0.0.1:5173 (HTTP $code)"
  FAILED+=("frontend")
fi
echo "=================================================="

if [ "${#FAILED[@]}" -gt 0 ]; then
  fail "以下服务未就绪: ${FAILED[*]}，日志目录: $LOG_DIR"
fi

log "全部服务启动完成 🎉"
echo ""
echo "  前端地址: http://127.0.0.1:5173   (首次启动请查看 kcloude-auth.log 中的一次性管理员密码)"
echo "  网关地址: http://127.0.0.1:8080"
echo "  服务日志: $LOG_DIR/<服务名>.log"
echo "  停止服务: screen -S $SCREEN_BACKEND -X quit; screen -S $SCREEN_WEB -X quit"
