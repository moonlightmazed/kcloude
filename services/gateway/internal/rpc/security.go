package rpc

import (
	"time"

	"github.com/cloudwego/kitex/client"

	"kcloude/kcloude-api/kitex_gen/security/securityservice"
)

// NewSecurityClient 创建安全服务的 Kitex RPC 客户端（登录、令牌校验、审计写入）。
func NewSecurityClient(addr string) (securityservice.Client, error) {
	return securityservice.NewClient(
		"SecurityService",
		client.WithHostPorts(addr),
		client.WithRPCTimeout(3*time.Second),
		client.WithConnectTimeout(2*time.Second),
	)
}
