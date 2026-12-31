package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

type maintenanceState struct {
	mu     sync.Mutex
	active bool
	until  time.Time
}

var gatewayMaintenance maintenanceState

func (gw *Gateway) platformMaintenanceActive(ctx context.Context) bool {
	gatewayMaintenance.mu.Lock()
	if time.Now().Before(gatewayMaintenance.until) {
		active := gatewayMaintenance.active
		gatewayMaintenance.mu.Unlock()
		return active
	}
	gatewayMaintenance.mu.Unlock()
	target := strings.TrimRight(gw.Services["ops"], "/") + "/internal/maintenance"
	reqCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return false
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := gw.HTTP.Do(req)
	active := false
	if err == nil {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var parsed struct {
			Data struct {
				Maintenance bool `json:"maintenance"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &parsed) == nil {
			active = parsed.Data.Maintenance
		}
	}
	gatewayMaintenance.mu.Lock()
	gatewayMaintenance.active = active
	gatewayMaintenance.until = time.Now().Add(time.Second)
	gatewayMaintenance.mu.Unlock()
	return active
}

func (gw *Gateway) maintenance(ctx context.Context, c *app.RequestContext) {
	method := strings.ToUpper(string(c.Request.Method()))
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		c.Next(ctx)
		return
	}
	if gw.platformMaintenanceActive(ctx) {
		response.Fail(c, http.StatusServiceUnavailable, "平台正在执行恢复维护，请稍后重试")
		c.Abort()
		return
	}
	c.Next(ctx)
}
