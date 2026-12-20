package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/middleware"
)

type licenseGateCache struct {
	mu      sync.Mutex
	status  string
	checked time.Time
}

var licenseGate licenseGateCache

// licenseExpired 通过系统服务校验许可证状态，带 30 秒缓存；服务不可用或未配置时不拦截。
func (gw *Gateway) licenseExpired(ctx context.Context) bool {
	licenseGate.mu.Lock()
	if time.Since(licenseGate.checked) < 30*time.Second {
		expired := licenseGate.status == "已过期"
		licenseGate.mu.Unlock()
		return expired
	}
	licenseGate.mu.Unlock()

	status := ""
	target := strings.TrimRight(gw.Services["system"], "/")
	if target != "" {
		reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target+"/internal/license", nil)
		if err == nil {
			middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
			if resp, err := gw.HTTP.Do(req); err == nil {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
				_ = resp.Body.Close()
				var parsed struct {
					Code int `json:"code"`
					Data struct {
						Status string `json:"status"`
					} `json:"data"`
				}
				if resp.StatusCode < 300 && json.Unmarshal(raw, &parsed) == nil && parsed.Code == 0 {
					status = parsed.Data.Status
				}
			}
		}
	}
	licenseGate.mu.Lock()
	licenseGate.status = status
	licenseGate.checked = time.Now()
	licenseGate.mu.Unlock()
	return status == "已过期"
}
