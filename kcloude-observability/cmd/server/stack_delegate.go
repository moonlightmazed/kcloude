package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

// P10 起 Monitoring / Logging / alerting-drivers 的安装与状态由 workload 的
// cluster-tools 统一管理；旧的 /api/observability/stacks* 路由保留为兼容入口，
// 将请求转发到 workload，并保持原有响应结构供既有调用方使用。
func registerDelegatedObservabilityStackRoutes(h *server.Hertz) {
	h.GET("/api/observability/stacks", delegatedObservabilityStacksHandler)
	h.POST("/api/observability/stacks/install", delegatedObservabilityStackActionHandler("install"))
	h.POST("/api/observability/stacks/uninstall", delegatedObservabilityStackActionHandler("uninstall"))
	h.POST("/api/observability/stacks/remove-crds", delegatedObservabilityStackActionHandler("remove-crds"))
	h.POST("/api/observability/stacks/configure", delegatedObservabilityStackActionHandler("configure"))
}

func observabilityWorkloadRequest(ctx context.Context, c *app.RequestContext, method, path string, payload any) (int, map[string]any, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	target := strings.TrimRight(config.Get("SVC_WORKLOAD", "http://127.0.0.1:9002"), "/") + path
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c != nil {
		c.Request.Header.VisitAll(func(name, value []byte) {
			key := string(name)
			if strings.HasPrefix(key, "X-Auth-") || strings.EqualFold(key, middleware.HeaderGatewayAuth) {
				req.Header.Set(key, string(value))
			}
		})
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("集群工具服务不可用: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, err
	}
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &envelope)
	}
	out := map[string]any{}
	if len(envelope.Data) > 0 {
		var decoded any
		if json.Unmarshal(envelope.Data, &decoded) == nil {
			switch value := decoded.(type) {
			case map[string]any:
				out = value
			case []any:
				out = map[string]any{"items": value}
			}
		}
	}
	if envelope.Message != "" {
		out["message"] = envelope.Message
	}
	return resp.StatusCode, out, nil
}

func delegatedObservabilityStacksHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	status, payload, err := observabilityWorkloadRequest(ctx, c, http.MethodGet, "/api/workload/cluster-tools?cluster="+cluster, nil)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	if status < 200 || status >= 300 {
		message := fmt.Sprint(payload["message"])
		if message == "" || message == "<nil>" {
			message = "读取集群工具状态失败"
		}
		response.Fail(c, status, message)
		return
	}
	items, _ := payload["items"].([]any)
	stacks := map[string]any{}
	for _, raw := range items {
		row, _ := raw.(map[string]any)
		if row == nil {
			continue
		}
		id := mapString(row, "id", mapString(row, "tool", ""))
		switch id {
		case "monitoring", "logging", "alerting-drivers":
			row["component"] = id
			stacks[id] = row
		}
	}
	response.OK(c, stacks)
}

func delegatedObservabilityStackActionHandler(action string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeStackBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		cluster := mapString(body, "cluster", "")
		if cluster == "" {
			cluster = strings.TrimSpace(string(c.Query("cluster")))
		}
		component := strings.ToLower(mapString(body, "component", ""))
		if cluster == "" || component == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 cluster 或 component")
			return
		}
		components := []string{component}
		if component == "all" {
			if action == "configure" {
				response.Fail(c, http.StatusBadRequest, "修改配置需要指定具体组件")
				return
			}
			components = []string{"monitoring", "logging"}
		} else if component != "monitoring" && component != "logging" && component != "alerting-drivers" {
			response.Fail(c, http.StatusBadRequest, "component 必须为 monitoring、logging、alerting-drivers 或 all")
			return
		}
		version := mapString(body, "version", "")
		overrides, err := stackOverridesFromBody(body)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		for _, item := range components {
			payload := map[string]any{"cluster": cluster, "tool": item}
			path := "/api/workload/cluster-tools/" + action
			switch action {
			case "install":
				if version != "" {
					payload["version"] = version
				}
				if len(overrides) > 0 {
					payload["values"] = overrides
				}
			case "configure":
				path = "/api/workload/cluster-tools/" + item + "/configure"
				payload["values"] = overrides
			case "uninstall", "remove-crds":
			default:
				response.Fail(c, http.StatusBadRequest, "不支持的操作")
				return
			}
			status, result, requestErr := observabilityWorkloadRequest(ctx, c, http.MethodPost, path, payload)
			if requestErr != nil {
				response.Fail(c, http.StatusBadGateway, requestErr.Error())
				return
			}
			if status < 200 || status >= 300 {
				message := fmt.Sprint(result["message"])
				if message == "" || message == "<nil>" {
					message = "集群工具操作失败"
				}
				response.Fail(c, status, message)
				return
			}
			if len(components) == 1 {
				response.OK(c, result)
				return
			}
		}
		response.OK(c, map[string]any{"status": "Pending"})
	}
}
