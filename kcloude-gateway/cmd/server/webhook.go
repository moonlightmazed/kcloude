package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/netguard"
)

type webhookConfigEnvelope struct {
	Code int `json:"code"`
	Data struct {
		URL string `json:"url"`
	} `json:"data"`
}

func (gw *Gateway) webhookURL(ctx context.Context) string {
	target := gw.Services["system"]
	if target == "" {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/api/system/webhook-config", nil)
	if err != nil {
		return ""
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := gw.HTTP.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return ""
	}
	var parsed webhookConfigEnvelope
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&parsed); err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Data.URL)
}

type webhookPayload struct {
	Event     string `json:"event"`
	Method    string `json:"method"`
	Path      string `json:"path"`
	Actor     string `json:"actor"`
	Cluster   string `json:"cluster"`
	Status    int    `json:"status"`
	Timestamp string `json:"timestamp"`
}

// dispatchWebhook 把网关成功写操作异步投递到系统设置中订阅的 Webhook 地址。
func (gw *Gateway) dispatchWebhook(method, path, actor, cluster string, status int) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	target := gw.webhookURL(ctx)
	if target == "" {
		return
	}
	if _, err := netguard.ValidateURL(ctx, target); err != nil {
		logger.Printf("[gateway] webhook 地址被拒绝: %v", err)
		return
	}
	payload := webhookPayload{
		Event:     "api.change",
		Method:    method,
		Path:      path,
		Actor:     actor,
		Cluster:   cluster,
		Status:    status,
		Timestamp: time.Now().Format(time.RFC3339),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		logger.Printf("[gateway] webhook 构造请求失败: %v", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "KubeMan-Webhook/1.0")
	req.Header.Set("X-KubeMan-Event", payload.Event)
	safeClient := netguard.SafeHTTPClient(4 * time.Second)
	resp, err := safeClient.Do(req)
	if err != nil {
		logger.Printf("[gateway] webhook 投递 %s 失败: %v", target, err)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode >= 300 {
		logger.Printf("[gateway] webhook 投递 %s 返回状态 %d", target, resp.StatusCode)
	}
}
