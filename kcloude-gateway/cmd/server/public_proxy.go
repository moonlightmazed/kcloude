package main

import (
	"context"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
)

// publicProxy forwards capability-authenticated Agent/bootstrap endpoints to
// the cluster service. It preserves WebSocket upgrades and streaming bodies.
func (gw *Gateway) publicProxy(target string) app.HandlerFunc {
	base, err := url.Parse(strings.TrimRight(target, "/"))
	if err != nil {
		logger.Printf("[gateway] invalid public proxy target %q: %v", target, err)
		return func(ctx context.Context, c *app.RequestContext) {
			c.String(http.StatusBadGateway, "backend unavailable")
		}
	}
	proxy := httputil.NewSingleHostReverseProxy(base)
	proxy.FlushInterval = -1
	proxy.Director = nil
	proxy.Rewrite = func(pr *httputil.ProxyRequest) {
		pr.SetURL(base)
		pr.Out.Host = base.Host
		middleware.ApplyInternalHeaders(pr.Out.Header, config.InternalToken(), config.JWTSecret())
	}
	handler := adaptor.HertzHandler(proxy)
	return func(ctx context.Context, c *app.RequestContext) {
		handler(ctx, c)
	}
}
