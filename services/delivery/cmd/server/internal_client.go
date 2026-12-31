package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
)

func callWorkloadDeployment(ctx context.Context, cluster, namespace, name, action string, body map[string]any) (map[string]any, error) {
	target := strings.TrimRight(config.Get("SVC_WORKLOAD", "http://127.0.0.1:9002"), "/") +
		"/internal/workload/deployments/" + url.PathEscape(cluster) + "/" + url.PathEscape(namespace) + "/" + url.PathEscape(name) + "/" + action
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	identity := middleware.IdentityFromContext(ctx)
	if identity == nil || strings.TrimSpace(identity.Actor) == "" {
		return nil, fmt.Errorf("缺少调用者身份")
	}
	middleware.SetGatewayIdentityScope(req.Header, config.JWTSecret(), identity.Actor,
		strings.Join(identity.Roles, ","), "", "", strings.Join(identity.Groups, ","))
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("调用工作负载服务失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var envelope struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("解析工作负载服务响应失败: %w", err)
	}
	if resp.StatusCode >= 300 || envelope.Code != 0 {
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("%s", message)
	}
	return envelope.Data, nil
}

func auditDelivery(actor, action, cluster, detail, result string) {
	payload, _ := json.Marshal(map[string]any{
		"actor":    actor,
		"action":   action,
		"resource": "releases",
		"cluster":  cluster,
		"detail":   detail,
		"result":   result,
	})
	target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + "/internal/audit"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		logger.Printf("[delivery] 写入发布审计失败: %v", err)
		return
	}
	_ = resp.Body.Close()
}
