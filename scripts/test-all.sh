#!/usr/bin/env bash
# 逐个模块执行 go test ./...（根目录测试入口）
set -euo pipefail
cd "$(dirname "$0")/.."

modules=(kcloude-*)
modules+=(backend)

for dir in "${modules[@]}"; do
  [ -f "$dir/go.mod" ] || continue
  echo "==> $dir: go test ./..."
  (cd "$dir" && go test ./...)
done

echo "全部模块测试通过"
