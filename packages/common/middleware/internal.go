package middleware

import (
	"context"
	"crypto/subtle"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/response"
)

// InternalToken 校验网关到内部服务的共享令牌（请求头 X-Internal-Token）。
// 健康检查与登录等无需内部令牌的路径由调用方保证；这里豁免 /healthz。
func InternalToken(expected string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if string(c.Request.URI().Path()) == "/healthz" {
			c.Next(ctx)
			return
		}
		got := string(c.GetHeader("X-Internal-Token"))
		if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
			response.Fail(c, http.StatusUnauthorized, "缺少或无效的内部服务令牌")
			c.Abort()
			return
		}
		c.Next(ctx)
	}
}
