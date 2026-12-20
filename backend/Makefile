.PHONY: build tidy seed up up-full down logs run

build:
	go build ./...

tidy:
	go mod tidy

# 重新生成建表与最小初始化 SQL（仅管理员和基础配置）
seed:
	node deploy/scripts/gen-seed.mjs

# 启动必需中间件（MySQL + Redis）
up:
	docker compose -f deploy/docker-compose.yml up -d mysql redis

# 启动全部中间件（含 Kafka、Elasticsearch）
up-full:
	docker compose -f deploy/docker-compose.yml up -d

down:
	docker compose -f deploy/docker-compose.yml down

logs:
	tail -f logs/*.log

run:
	bash scripts/run-all.sh
