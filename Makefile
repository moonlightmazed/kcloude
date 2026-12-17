.PHONY: build build-modules test tidy run-legacy

# 工作区模式：go build all 编译 go.work 内全部模块（含 backend 旧模块，迁移期使用）
build:
	go build all

# 逐个模块执行 go build ./...（每个模块内 ./... 才匹配该模块包）
build-modules:
	bash scripts/build-all.sh

# 逐个模块执行 go test ./...
test:
	@set -e; for d in kcloude-* backend; do [ -f "$$d/go.mod" ] || continue; echo "==> $$d: go test ./..."; (cd "$$d" && go test ./...); done

tidy:
	go work sync

# 迁移期间旧后端仍可单独启动
run-legacy:
	bash backend/scripts/run-all.sh
