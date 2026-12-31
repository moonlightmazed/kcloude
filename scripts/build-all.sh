#!/usr/bin/env bash
# 逐个模块执行编译检查（根目录构建入口）。
# 输出到临时目录，避免在模块目录下残留 server 等可执行文件。
set -euo pipefail
cd "$(dirname "$0")/.."

BUILD_DIR="$(mktemp -d)"
trap 'rm -rf "$BUILD_DIR"' EXIT

modules=(services/* packages/*)

for dir in "${modules[@]}"; do
  [ -f "$dir/go.mod" ] || continue
  echo "==> $dir: go build ./..."
  if [ -d "$dir/cmd" ]; then
    (cd "$dir" && go build -o "$BUILD_DIR/" ./...)
  else
    (cd "$dir" && go build ./...)
  fi
done

echo "全部模块编译通过"
