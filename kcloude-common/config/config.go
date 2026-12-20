package config

import (
	"errors"
	"os"
	"strings"
)

const (
	// DefaultJWTSecret 仅用于本地开发；生产环境（APP_ENV=prod）必须覆盖。
	DefaultJWTSecret = "kcloudde-dev-secret-change-me"
	// DefaultInternalToken 是网关到后端服务的内部调用令牌，生产环境必须覆盖。
	DefaultInternalToken = "kcloude-internal-dev-token"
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
	return Get("JWT_SECRET", DefaultJWTSecret)
}

func SecurityRPCAddr() string {
	return Get("SECURITY_RPC_ADDR", "127.0.0.1:8881")
}

// InternalToken 是网关访问内部服务时携带的共享令牌；未配置时使用本地开发默认值。
func InternalToken() string {
	return Get("INTERNAL_TOKEN", DefaultInternalToken)
}

// IsProd 报告当前是否为生产环境。
func IsProd() bool {
	return strings.EqualFold(Get("APP_ENV", "dev"), "prod")
}

// EnsureProductionSecrets 在生产环境拒绝使用默认或缺失的关键密钥。
func EnsureProductionSecrets() error {
	if !IsProd() {
		return nil
	}
	if JWTSecret() == DefaultJWTSecret || len(JWTSecret()) < 32 {
		return errors.New("生产环境（APP_ENV=prod）必须设置至少 32 位的非默认 JWT_SECRET")
	}
	if InternalToken() == DefaultInternalToken || len(InternalToken()) < 24 {
		return errors.New("生产环境（APP_ENV=prod）必须设置至少 24 位的非默认 INTERNAL_TOKEN")
	}
	if strings.TrimSpace(os.Getenv("KUBECONFIG_ENC_KEY")) == "" {
		return errors.New("生产环境（APP_ENV=prod）必须单独设置 KUBECONFIG_ENC_KEY，禁止由 JWT_SECRET 派生")
	}
	return nil
}
