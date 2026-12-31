package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol"

	"kcloude/kcloude-api/kitex_gen/common"
	"kcloude/kcloude-common/auditlog"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
)

type gatewayAuditLevelCache struct {
	mu        sync.Mutex
	level     int
	checkedAt time.Time
}

var gatewayAuditLevel gatewayAuditLevelCache

func (gw *Gateway) auditLevel(ctx context.Context) int {
	gatewayAuditLevel.mu.Lock()
	if time.Since(gatewayAuditLevel.checkedAt) < 10*time.Second {
		level := gatewayAuditLevel.level
		gatewayAuditLevel.mu.Unlock()
		return level
	}
	gatewayAuditLevel.mu.Unlock()
	level := 1
	target := strings.TrimRight(gw.Services["system"], "/")
	if target != "" {
		reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target+"/internal/settings?key=audit-log-level", nil)
		if err == nil {
			middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
			client := gw.HTTP
			if client == nil {
				client = &http.Client{Timeout: 2 * time.Second}
			}
			if resp, doErr := client.Do(req); doErr == nil {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
				_ = resp.Body.Close()
				var parsed struct {
					Data struct {
						Value any `json:"value"`
					} `json:"data"`
				}
				if json.Unmarshal(raw, &parsed) == nil {
					var value int
					if _, scanErr := fmt.Sscan(strings.TrimSpace(fmt.Sprint(parsed.Data.Value)), &value); scanErr == nil && value >= 0 && value <= 3 {
						level = value
					}
				}
			}
		}
		cancel()
	}
	gatewayAuditLevel.mu.Lock()
	gatewayAuditLevel.level = level
	gatewayAuditLevel.checkedAt = time.Now()
	gatewayAuditLevel.mu.Unlock()
	return level
}

func auditPathCovered(path string) bool {
	if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/k8s/clusters/") {
		return true
	}
	return path == "/v1/cluster-shell" || path == "/v1/pod-terminal" || path == "/v1/tool-proxy" || strings.HasPrefix(path, "/v1/tool-proxy/")
}

func headerToMap(h *protocol.RequestHeader) http.Header {
	out := http.Header{}
	h.VisitAll(func(name, value []byte) {
		out.Add(string(name), string(value))
	})
	return out
}

func responseHeaderToMap(h *protocol.ResponseHeader) http.Header {
	out := http.Header{}
	h.VisitAll(func(name, value []byte) {
		out.Add(string(name), string(value))
	})
	return out
}

func auditAction(path, method string) string {
	lower := strings.ToLower(path)
	for _, marker := range []string{"exec", "shell", "port-forward", "portforward", "attach"} {
		if strings.Contains(lower, marker) {
			return method + " " + path + " [" + marker + "]"
		}
	}
	return method + " " + path
}

func auditPathParts(path string) (resourceType, resourceID string) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) >= 3 && parts[0] == "api" {
		resourceType = parts[1] + "/" + parts[2]
		if len(parts) >= 4 {
			resourceID = parts[3]
		}
		return
	}
	if strings.HasPrefix(path, "/k8s/clusters/") {
		resourceType = "k8s-proxy"
		if len(parts) >= 4 {
			resourceID = parts[2]
		}
		return
	}
	resourceType = "v1-proxy"
	return
}

func bodyFieldValue(raw []byte, keys ...string) string {
	if len(raw) == 0 {
		return ""
	}
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	for _, key := range keys {
		if value, ok := body[key]; ok && value != nil {
			text := strings.TrimSpace(fmt.Sprint(value))
			if text != "" && text != "<nil>" {
				return text
			}
		}
	}
	return ""
}

func (gw *Gateway) auditMiddleware() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		path := string(c.Request.URI().Path())
		if !auditPathCovered(path) {
			c.Next(ctx)
			return
		}
		method := string(c.Request.Method())
		reqHeaders := headerToMap(&c.Request.Header)
		reqBody := append([]byte(nil), c.Request.Body()...)
		query := string(c.Request.URI().QueryString())
		c.Next(ctx)

		level := gw.auditLevel(ctx)
		if level <= 0 {
			return
		}
		status := c.Response.StatusCode()
		actor := "-"
		groups := []string{}
		if value, ok := c.Get("user"); ok {
			if user, ok := value.(*common.UserInfo); ok && user != nil {
				actor = user.Username
				groups = append(groups, user.Roles...)
			}
		}
		if decision, ok := c.Get("rbacDecision"); ok {
			if d, ok := decision.(*rbacDecision); ok && d != nil && len(d.Groups) > 0 {
				groups = append(groups, d.Groups...)
			}
		}
		resourceType, resourceID := auditPathParts(path)
		cluster := strings.TrimSpace(string(c.Query("cluster")))
		if cluster == "" {
			cluster = bodyFieldValue(reqBody, "cluster")
		}
		namespace := strings.TrimSpace(string(c.Query("namespace")))
		if namespace == "" {
			namespace = bodyFieldValue(reqBody, "namespace")
		}
		result := "成功"
		if status >= 400 {
			result = "拒绝"
		}
		event := map[string]any{
			"time":          time.Now().Format("2006-01-02 15:04:05"),
			"timestamp":     time.Now().Format(time.RFC3339Nano),
			"actor":         actor,
			"user":          actor,
			"requestUser":   actor,
			"requestGroups": groups,
			"ip":            c.ClientIP(),
			"sourceIP":      c.ClientIP(),
			"method":        method,
			"path":          path,
			"requestURI":    path,
			"query":         query,
			"responseCode":  status,
			"result":        result,
			"detail":        fmt.Sprintf("HTTP %d %s %s", status, method, path),
			"action":        auditAction(path, method),
			"resource":      path,
			"resourceType":  resourceType,
			"resourceId":    resourceID,
			"cluster":       cluster,
			"namespace":     namespace,
			"level":         level,
			"headers":       auditlog.RedactHeaders(reqHeaders),
		}
		isLogin := path == "/api/auth/login"
		if level >= 2 || isLogin {
			event["requestBody"] = auditlog.RedactBody(reqBody)
		}
		if level >= 3 {
			event["responseHeaders"] = auditlog.RedactHeaders(responseHeaderToMap(&c.Response.Header))
			event["responseBody"] = auditlog.RedactBody(c.Response.Body())
		}
		go gw.sendAuditEvent(event)
	}
}

func (gw *Gateway) sendAuditEvent(event map[string]any) {
	target := strings.TrimRight(gw.Services["security"], "/")
	if target == "" {
		return
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target+"/internal/audit", bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	client := gw.HTTP
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		logger.Printf("[gateway] 写入审计失败: %v", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		logger.Printf("[gateway] 写入审计失败: HTTP %d", resp.StatusCode)
	}
}
