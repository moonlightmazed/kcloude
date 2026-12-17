package conf

import "os"

// Name 是模块名，Listen 默认监听地址。
const (
	Name           = "kcloude-common"
	defaultListen  = ""
)

type Config struct {
	Name   string
	Listen string
}

// Load 读取模块配置（阶段 1 骨架，仅支持环境变量）。
func Load() Config {
	listen := os.Getenv("COMMON_LISTEN")
	if listen == "" {
		listen = defaultListen
	}
	return Config{Name: Name, Listen: listen}
}
