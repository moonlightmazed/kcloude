.PHONY: build test dev infra tidy

# 构建全部 Go 模块（services/* + packages/*）
build:
	bash scripts/build-all.sh

# 运行全部 Go 模块测试
test:
	bash scripts/test-all.sh

# 本地启动基础设施、后端服务与前端
dev:
	bash scripts/start-all.sh

# 仅启动本地中间件（MySQL / Redis / Kafka / Elasticsearch）
infra:
	docker compose -f deploy/docker-compose.yml up -d

tidy:
	go work sync
