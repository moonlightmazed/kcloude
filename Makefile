.PHONY: build build-modules test tidy run-legacy

# 根目录构建入口：逐个模块执行 go build ./...
build:
	bash scripts/build-all.sh

build-modules:
	bash scripts/build-all.sh

# 根目录测试入口：逐个模块执行 go test ./...
test:
	bash scripts/test-all.sh

tidy:
	go work sync

# 迁移期间旧后端仍可单独启动
run-legacy:
	bash backend/scripts/run-all.sh
