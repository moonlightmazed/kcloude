package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-api/kitex_gen/common"
	"kcloude/kcloude-api/kitex_gen/security"
	"kcloude/kcloude-common/errcode"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

// verifyToken 通过安全服务 RPC 校验令牌，供公共鉴权中间件调用。
func (gw *Gateway) verifyToken(ctx context.Context, token string) (*middleware.VerifyResult, error) {
	res, err := gw.Security.VerifyToken(ctx, &security.VerifyRequest{Token: token})
	if err != nil {
		return nil, err
	}
	return &middleware.VerifyResult{User: res.User, Code: int(res.Code), Message: res.Message}, nil
}

func (gw *Gateway) login(ctx context.Context, c *app.RequestContext) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	raw, err := c.Body()
	if err != nil || json.Unmarshal(raw, &body) != nil {
		response.Fail(c, http.StatusBadRequest, "请求体格式错误")
		return
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, err := gw.Security.Login(rpcCtx, &security.LoginRequest{Username: body.Username, Password: body.Password})
	if err != nil {
		logger.Printf("[gateway] Login RPC 失败: %v", err)
		response.Fail(c, http.StatusServiceUnavailable, "安全服务暂不可用")
		return
	}
	if res.Code != errcode.OK {
		status := http.StatusUnauthorized
		if res.Code == errcode.Forbidden {
			status = http.StatusForbidden
		} else if res.Code >= errcode.InternalError {
			status = http.StatusInternalServerError
		} else if res.Code == errcode.BadRequest {
			status = http.StatusBadRequest
		}
		response.Fail(c, status, res.Message)
		return
	}
	response.OK(c, map[string]any{
		"token": res.Token,
		"user":  userToMap(res.User),
	})
}

func userToMap(u *common.UserInfo) map[string]any {
	if u == nil {
		return nil
	}
	return map[string]any{
		"username": u.Username,
		"name":     u.Name,
		"email":    u.Email,
		"roles":    u.Roles,
		"clusters": u.Clusters,
		"mfa":      u.Mfa,
		"status":   u.Status,
	}
}

func (gw *Gateway) proxy(ctx context.Context, c *app.RequestContext) {
	path := string(c.Request.URI().Path())
	if !strings.HasPrefix(path, "/api/") {
		response.Fail(c, http.StatusNotFound, "接口不存在")
		return
	}
	rest := strings.TrimPrefix(path, "/api/")
	module := rest
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		module = rest[:i]
	}
	target, ok := gw.Services[module]
	if !ok {
		response.Fail(c, http.StatusNotFound, "未知模块")
		return
	}

	method := string(c.Request.Method())
	targetURL := target + path
	if raw := string(c.Request.URI().QueryString()); raw != "" {
		targetURL += "?" + raw
	}
	reqBody, err := c.Body()
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "读取请求体失败")
		return
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, bytes.NewReader(reqBody))
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "构造转发请求失败")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := gw.HTTP.Do(req)
	if err != nil {
		logger.Printf("[gateway] 转发 %s %s 失败: %v", method, targetURL, err)
		response.Fail(c, http.StatusBadGateway, "后端服务暂不可用")
		return
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "读取后端响应失败")
		return
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 && method != http.MethodGet {
		gw.recordAudit(c, method, path)
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json; charset=utf-8"
	}
	c.Data(resp.StatusCode, contentType, respBody)
}

func (gw *Gateway) recordAudit(c *app.RequestContext, method, path string) {
	actor := "-"
	if v, ok := c.Get("user"); ok {
		if u, ok := v.(*common.UserInfo); ok && u != nil {
			actor = u.Username
		}
	}
	event := &security.AuditEvent{
		Actor:    actor,
		Action:   method + " " + path,
		Resource: path,
		Detail:   "网关写操作",
		Ip:       c.ClientIP(),
		Cluster:  string(c.Query("cluster")),
		Result_:  "成功",
	}
	go func() {
		auditCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := gw.Security.WriteAudit(auditCtx, event); err != nil {
			logger.Printf("[gateway] WriteAudit RPC 失败: %v", err)
		}
	}()
}

func (gw *Gateway) count(ctx context.Context, module, resource, query string) int64 {
	target := gw.Services[module]
	if target == "" {
		return 0
	}
	url := target + "/api/" + module + "/" + resource + "?page=1&pageSize=1" + query
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0
	}
	resp, err := gw.HTTP.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	var parsed response.ListEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return 0
	}
	return parsed.Total
}

func (gw *Gateway) overview(ctx context.Context, c *app.RequestContext) {
	type item struct {
		key      string
		module   string
		resource string
		query    string
	}
	items := []item{
		{"clusters", "cluster", "clusters", ""},
		{"nodes", "cluster", "nodes", ""},
		{"deployments", "workload", "deployments", ""},
		{"pods", "workload", "pods", ""},
		{"services", "network", "services", ""},
		{"firingAlerts", "observability", "alert-events", "&status=Firing"},
	}
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out := make(map[string]int64, len(items))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, it := range items {
		wg.Add(1)
		go func(it item) {
			defer wg.Done()
			n := gw.count(callCtx, it.module, it.resource, it.query)
			mu.Lock()
			out[it.key] = n
			mu.Unlock()
		}(it)
	}
	wg.Wait()
	response.OK(c, out)
}
