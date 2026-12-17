package main

import (
	"log"

	"kcloude/kcloude-observability/internal/conf"
)

func main() {
	cfg := conf.Load()
	log.Printf("[%s] 骨架已就绪，业务代码将在阶段 3/4 迁入（监听配置：%s）", cfg.Name, cfg.Listen)
}
