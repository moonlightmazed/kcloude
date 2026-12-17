package config

import (
	"os"
	"strings"
)

// Get 读取环境变量，不存在时返回默认值。
func Get(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// GetList 读取逗号分隔的环境变量。
func GetList(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func MySQLDSN() string {
	return Get("MYSQL_DSN", "root:root@tcp(127.0.0.1:13306)/kcloudde?parseTime=true&charset=utf8mb4&loc=Local")
}

func JWTSecret() string {
	return Get("JWT_SECRET", "kcloudde-dev-secret-change-me")
}

func SecurityRPCAddr() string {
	return Get("SECURITY_RPC_ADDR", "127.0.0.1:8881")
}
