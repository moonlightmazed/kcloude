package conf

import "os"

// Name 是模块名，Listen 默认监听地址。
const (
	Name           = "kcloude-workload"
	defaultListen  = "127.0.0.1:9002"
)

type Config struct {
	Name   string
	Listen string
}

// Load 读取模块配置（阶段 1 骨架，仅支持环境变量）。
func Load() Config {
	listen := os.Getenv("WORKLOAD_LISTEN")
	if listen == "" {
		listen = defaultListen
	}
	return Config{Name: Name, Listen: listen}
}
