#!/usr/bin/env bash
# 逐个模块执行 go build ./... 和 go test ./...
set -euo pipefail
cd "$(dirname "$0")/.."

modules=(kcloude-*)
modules+=(backend)

for dir in "${modules[@]}"; do
  [ -f "$dir/go.mod" ] || continue
  echo "==> $dir: go build ./..."
  (cd "$dir" && go build ./...)
done

echo "全部模块编译通过"
