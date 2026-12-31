// Package middleware 提供 Hertz HTTP 中间件。
package middleware

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/errcode"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/response"
)

// VerifyResult 是令牌校验结果，User 会写入请求上下文 key "user"。
type VerifyResult struct {
	User    any
	Code    int
	Message string
}

// Verifier 调用鉴权服务校验令牌。
type Verifier func(ctx context.Context, token string) (*VerifyResult, error)

// Auth 返回 JWT 鉴权中间件，行为与原网关 authMiddleware 保持一致。
func Auth(verifier Verifier) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		path := string(c.Request.URI().Path())
		if path == "/api/auth/login" || path == "/healthz" {
			c.Next(ctx)
			return
		}
		header := string(c.GetHeader("Authorization"))
		token := ""
		if strings.HasPrefix(strings.ToLower(header), "bearer ") {
			token = strings.TrimSpace(header[7:])
		}
		if token == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少访问令牌")
			c.Abort()
			return
		}
		verifyCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		res, err := verifier(verifyCtx, token)
		if err != nil {
			logger.Printf("[gateway] VerifyToken RPC 失败: %v", err)
			response.Fail(c, http.StatusServiceUnavailable, "安全服务暂不可用")
			c.Abort()
			return
		}
		if res == nil {
			response.Fail(c, errcode.Unauthorized, "令牌无效或已过期")
			c.Abort()
			return
		}
		if res.Code != errcode.OK || res.User == nil {
			msg := res.Message
			if msg == "" {
				msg = "令牌无效或已过期"
			}
			status := http.StatusUnauthorized
			if res.Code == errcode.Forbidden {
				status = http.StatusForbidden
			} else if res.Code >= errcode.InternalError {
				status = http.StatusServiceUnavailable
			}
			response.Fail(c, status, msg)
			c.Abort()
			return
		}
		c.Set("user", res.User)
		c.Next(ctx)
	}
}
