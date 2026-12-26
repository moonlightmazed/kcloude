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
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-api/kitex_gen/common"
	"kcloude/kcloude-api/kitex_gen/security"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/errcode"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

// verifyToken 通过安全服务 RPC 校验令牌，供公共鉴权中间件调用。
func (gw *Gateway) verifyToken(ctx context.Context, token string) (*middleware.VerifyResult, error) {
	if strings.HasPrefix(token, "km_") {
		return gw.verifyAPIToken(ctx, token)
	}
	res, err := gw.Security.VerifyToken(ctx, &security.VerifyRequest{Token: token})
	if err != nil {
		return nil, err
	}
	return &middleware.VerifyResult{User: res.User, Code: int(res.Code), Message: res.Message}, nil
}

type apiTokenVerifyEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Username string   `json:"username"`
		Name     string   `json:"name"`
		Email    string   `json:"email"`
		Roles    []string `json:"roles"`
		Clusters string   `json:"clusters"`
		Mfa      bool     `json:"mfa"`
		Status   string   `json:"status"`
	} `json:"data"`
}

func (gw *Gateway) verifyAPIToken(ctx context.Context, token string) (*middleware.VerifyResult, error) {
	target := gw.Services["system"]
	if target == "" {
		return nil, fmt.Errorf("system service not configured")
	}
	body, _ := json.Marshal(map[string]string{"token": token})
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target+"/internal/verify-token", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Token", config.InternalToken())
	req.Header.Set(middleware.HeaderGatewayAuth, middleware.GatewayAuthValue(config.JWTSecret()))
	resp, err := gw.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var parsed apiTokenVerifyEnvelope
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析 API Token 校验结果失败: %w", err)
	}
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("system service unavailable: %s", parsed.Message)
	}
	if resp.StatusCode >= 400 || parsed.Code != errcode.OK {
		msg := parsed.Message
		if msg == "" {
			msg = "令牌无效或已过期"
		}
		code := parsed.Code
		if code == 0 {
			code = errcode.Unauthorized
		}
		return &middleware.VerifyResult{Code: code, Message: msg}, nil
	}
	return &middleware.VerifyResult{
		Code: errcode.OK,
		User: &common.UserInfo{
			Username: parsed.Data.Username,
			Name:     parsed.Data.Name,
			Email:    parsed.Data.Email,
			Roles:    parsed.Data.Roles,
			Clusters: parsed.Data.Clusters,
			Mfa:      parsed.Data.Mfa,
			Status:   parsed.Data.Status,
		},
	}, nil
}

func (gw *Gateway) login(ctx context.Context, c *app.RequestContext) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Otp      string `json:"otp"`
	}
	raw, err := c.Body()
	if err != nil || json.Unmarshal(raw, &body) != nil {
		response.Fail(c, http.StatusBadRequest, "请求体格式错误")
		return
	}
	rateKey := strings.ToLower(strings.TrimSpace(body.Username))
	if rateKey == "" || strings.TrimSpace(body.Password) == "" {
		response.Fail(c, http.StatusBadRequest, "用户名和密码不能为空")
		return
	}
	rateKey = c.ClientIP() + "|" + rateKey
	if gw.Limiter != nil && gw.Limiter.Blocked(rateKey) {
		c.Response.Header.Set("Retry-After", "60")
		response.Fail(c, http.StatusTooManyRequests, "登录失败次数过多，请稍后重试")
		return
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, err := gw.Security.Login(rpcCtx, &security.LoginRequest{Username: body.Username, Password: body.Password, Otp: body.Otp})
	if err != nil {
		logger.Printf("[gateway] Login RPC 失败: %v", err)
		gw.auditLogin(body.Username, c.ClientIP(), "失败", "安全服务暂不可用")
		response.Fail(c, http.StatusServiceUnavailable, "安全服务暂不可用")
		return
	}
	if res.Code != errcode.OK {
		if gw.Limiter != nil {
			gw.Limiter.Failure(rateKey)
		}
		gw.auditLogin(body.Username, c.ClientIP(), "失败", res.Message)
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
	if gw.Limiter != nil {
		gw.Limiter.Reset(rateKey)
	}
	gw.auditLogin(body.Username, c.ClientIP(), "成功", "用户登录")
	response.OK(c, map[string]any{
		"token": res.Token,
		"user":  userToMap(res.User),
	})
}

func (gw *Gateway) auditLogin(username, ip, result, detail string) {
	event := &security.AuditEvent{
		Actor:    strings.TrimSpace(username),
		Action:   "登录",
		Resource: "/api/auth/login",
		Detail:   detail,
		Ip:       ip,
		Result_:  result,
	}
	go func() {
		auditCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := gw.Security.WriteAudit(auditCtx, event); err != nil {
			logger.Printf("[gateway] 登录审计写入失败: %v", err)
		}
	}()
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
	timeout := proxyRequestTimeout(method, path)
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, targetURL, bytes.NewReader(reqBody))
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "构造转发请求失败")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Internal-Token", config.InternalToken())
	req.Header.Set(middleware.HeaderGatewayAuth, middleware.GatewayAuthValue(config.JWTSecret()))
	if v, ok := c.Get("user"); ok {
		if u, ok := v.(*common.UserInfo); ok && u != nil {
			clusters := u.Clusters
			namespaces := ""
			var groups []string
			if decision, ok := c.Get("rbacDecision"); ok {
				if d, ok := decision.(*rbacDecision); ok && d != nil {
					if d.Admin || d.AllClusters {
						clusters = "全部"
					} else if len(d.Clusters) > 0 {
						clusters = strings.Join(d.Clusters, ",")
					} else {
						clusters = "-"
					}
					if !d.AllNamespaces {
						if len(d.Namespaces) > 0 {
							namespaces = strings.Join(d.Namespaces, ",")
						} else {
							namespaces = "-"
						}
					}
					groups = d.Groups
				}
			}
			if groups != nil {
				middleware.SetGatewayIdentityForUser(req.Header, config.JWTSecret(), u.Username, u.Roles, []string{clusters}, []string{namespaces}, groups)
			} else {
				middleware.SetGatewayIdentityWithNamespaces(req.Header, config.JWTSecret(), u.Username, strings.Join(u.Roles, ","), clusters, namespaces)
			}
		}
	}

	resp, err := gw.HTTP.Do(req)
	if err != nil {
		logger.Printf("[gateway] 转发 %s %s 失败: %v", method, targetURL, err)
		response.Fail(c, http.StatusBadGateway, "后端服务暂不可用")
		gw.recordDeniedAudit(c, method, path, http.StatusBadGateway, "后端服务暂不可用")
		return
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "读取后端响应失败")
		gw.recordDeniedAudit(c, method, path, http.StatusBadGateway, "读取后端响应失败")
		return
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 && (method != http.MethodGet || sensitiveReadPath(path)) {
		gw.recordAudit(c, method, path, resp.StatusCode, "成功")
	}
	if resp.StatusCode >= 400 {
		gw.recordDeniedAudit(c, method, path, resp.StatusCode, string(respBody))
	}
	// 外部认证流程的 3xx（OAuth/OIDC/SAML 跳转）必须原样透传给浏览器，
	// 不能按业务错误信封改写，否则浏览器无法继续跳转到 IdP。
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if location := resp.Header.Get("Location"); location != "" {
			c.Response.Header.Set("Location", location)
		}
		c.Data(resp.StatusCode, resp.Header.Get("Content-Type"), respBody)
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBody))
		var parsed response.Envelope
		if json.Unmarshal(respBody, &parsed) == nil && parsed.Message != "" {
			msg = parsed.Message
		}
		code := resp.StatusCode
		if json.Unmarshal(respBody, &parsed) == nil && parsed.Code != 0 {
			code = parsed.Code
		}
		c.JSON(resp.StatusCode, response.Envelope{Code: code, Message: msg})
		return
	}
	// 集群白名单由各模块依据网关签名的 X-Auth-Clusters 在 SQL 层过滤，分页信息已是正确结果，网关不再二次过滤分页。
	respBody = filterSettingsForUser(c, method, path, respBody)

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json; charset=utf-8"
	}
	c.Data(resp.StatusCode, contentType, respBody)
}

func proxyRequestTimeout(method, path string) time.Duration {
	if method == http.MethodGet || method == http.MethodHead {
		return 15 * time.Second
	}
	if path == "/api/cluster/import-kubeconfig" {
		return 10 * time.Minute
	}
	if method == http.MethodDelete && strings.HasPrefix(path, "/api/cluster/clusters/") {
		return 10 * time.Minute
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/api/cluster/nodes/") && strings.HasSuffix(path, "/drain") {
		return 65 * time.Minute
	}
	return 60 * time.Second
}

// hiddenSettingKeys 是不对非管理员展示的系统设置项（通知渠道、Webhook、审计转发、许可证等）。
var hiddenSettingKeys = map[string]bool{
	"notifyChannels":   true,
	"apiTokens":        true,
	"webhookUrl":       true,
	"auditForward":     true,
	"auditForwardType": true,
	"auditForwardUrl":  true,
	"license":          true,
}

// filterSettingsForUser 对非管理员隐藏系统设置列表中的敏感项。
func filterSettingsForUser(c *app.RequestContext, method, path string, body []byte) []byte {
	if method != http.MethodGet || path != "/api/system/settings" {
		return body
	}
	v, _ := c.Get("user")
	u, _ := v.(*common.UserInfo)
	if u == nil || isAdmin(u) {
		return body
	}
	var env response.ListEnvelope
	if json.Unmarshal(body, &env) != nil || env.Data == nil {
		return body
	}
	kept := make([]map[string]any, 0, len(env.Data))
	for _, row := range env.Data {
		if hiddenSettingKeys[fmt.Sprint(row["key"])] {
			continue
		}
		kept = append(kept, row)
	}
	env.Data = kept
	env.Total = int64(len(kept))
	updated, err := json.Marshal(env)
	if err != nil {
		return body
	}
	return updated
}

func sensitiveReadPath(path string) bool {
	return path == "/api/config/secrets" || strings.HasPrefix(path, "/api/config/secrets/")
}

func (gw *Gateway) recordDeniedAudit(c *app.RequestContext, method, path string, status int, body string) {
	actor := "-"
	if v, ok := c.Get("user"); ok {
		if u, ok := v.(*common.UserInfo); ok && u != nil {
			actor = u.Username
		}
	}
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		if raw := c.Request.Body(); len(raw) > 0 {
			var payload map[string]any
			if json.Unmarshal(raw, &payload) == nil {
				cluster = strings.TrimSpace(fmt.Sprint(payload["cluster"]))
				if cluster == "<nil>" {
					cluster = ""
				}
			}
		}
	}
	event := &security.AuditEvent{
		Actor: actor, Action: method + " " + path, Resource: path,
		Detail: fmt.Sprintf("HTTP %d %s", status, strings.TrimSpace(body)),
		Ip:     c.ClientIP(), Cluster: cluster, Result_: "拒绝",
	}
	go func() {
		auditCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := gw.Security.WriteAudit(auditCtx, event); err != nil {
			logger.Printf("[gateway] 拒绝审计写入失败: %v", err)
		}
	}()
}

func (gw *Gateway) recordAudit(c *app.RequestContext, method, path string, status int, result string) {
	actor := "-"
	if v, ok := c.Get("user"); ok {
		if u, ok := v.(*common.UserInfo); ok && u != nil {
			actor = u.Username
		}
	}
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		if body := c.Request.Body(); len(body) > 0 {
			var payload map[string]any
			if json.Unmarshal(body, &payload) == nil {
				cluster = strings.TrimSpace(fmt.Sprint(payload["cluster"]))
				if cluster == "<nil>" {
					cluster = ""
				}
			}
		}
	}
	event := &security.AuditEvent{
		Actor:    actor,
		Action:   method + " " + path,
		Resource: path,
		Detail:   "网关写操作",
		Ip:       c.ClientIP(),
		Cluster:  cluster,
		Result_:  result,
	}
	go func() {
		auditCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := gw.Security.WriteAudit(auditCtx, event); err != nil {
			logger.Printf("[gateway] WriteAudit RPC 失败: %v", err)
		}
		gw.dispatchWebhook(method, path, actor, cluster, status)
	}()
}

func (gw *Gateway) count(ctx context.Context, module, resource, query string) int64 {
	n, _ := gw.countE(ctx, module, resource, query)
	return n
}

// countE 统计资源总数；后端不可用或响应异常时返回错误，调用方可据此标记数据不完整。
func (gw *Gateway) countE(ctx context.Context, module, resource, query string) (int64, error) {
	target := gw.Services[module]
	if target == "" {
		return 0, fmt.Errorf("unknown module %s", module)
	}
	url := target + "/api/" + module + "/" + resource + "?page=1&pageSize=1" + query
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("X-Internal-Token", config.InternalToken())
	req.Header.Set(middleware.HeaderGatewayAuth, middleware.GatewayAuthValue(config.JWTSecret()))
	resp, err := gw.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var parsed response.ListEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return 0, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("%s/%s 返回 HTTP %d", module, resource, resp.StatusCode)
	}
	return parsed.Total, nil
}

func (gw *Gateway) fetchAllRows(ctx context.Context, module, resource, query string) ([]map[string]any, error) {
	target := gw.Services[module]
	if target == "" {
		return nil, fmt.Errorf("unknown module %s", module)
	}
	rows := make([]map[string]any, 0)
	for page := 1; page <= 200; page++ {
		rowURL := fmt.Sprintf("%s/api/%s/%s?page=%d&pageSize=100%s", target, module, resource, page, query)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rowURL, nil)
		if err != nil {
			return nil, err
		}
		middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
		resp, err := gw.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		var parsed response.ListEnvelope
		decodeErr := json.NewDecoder(resp.Body).Decode(&parsed)
		_ = resp.Body.Close()
		if decodeErr != nil {
			return nil, decodeErr
		}
		rows = append(rows, parsed.Data...)
		if int64(len(rows)) >= parsed.Total || len(parsed.Data) < 100 {
			return rows, nil
		}
	}
	return rows, nil
}

func (gw *Gateway) overview(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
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
		{"degradedDeployments", "workload", "deployments", "&status=Degraded"},
		{"pods", "workload", "pods", ""},
		{"services", "network", "services", ""},
		{"firingAlerts", "observability", "alert-events", "&status=Firing"},
	}
	callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out := make(map[string]any, len(items)+3)
	partial := false
	var mu sync.Mutex
	var wg sync.WaitGroup
	clusterQuery := ""
	if cluster != "" {
		clusterQuery = "&cluster=" + url.QueryEscape(cluster)
	}
	for _, it := range items {
		wg.Add(1)
		go func(it item) {
			defer wg.Done()
			n, err := gw.countE(callCtx, it.module, it.resource, it.query+clusterQuery)
			if err != nil {
				logger.Printf("[gateway] 概览统计 %s/%s 失败: %v", it.module, it.resource, err)
			}
			mu.Lock()
			out[it.key] = n
			if err != nil {
				partial = true
			}
			mu.Unlock()
		}(it)
	}
	wg.Wait()
	unhealthyPods := int64(0)
	if pods, err := gw.fetchAllRows(callCtx, "workload", "pods", clusterQuery); err == nil {
		for _, pod := range pods {
			status := fmt.Sprint(pod["status"])
			if status != "Running" && status != "Succeeded" {
				unhealthyPods++
			}
		}
		out["unhealthyPods"] = unhealthyPods
	} else {
		// 查询失败时不写入 0，避免把“不可用”展示成“无异常”。
		logger.Printf("[gateway] 概览统计异常 Pod 失败: %v", err)
		partial = true
	}
	if services, err := gw.fetchAllRows(callCtx, "network", "services", clusterQuery); err == nil {
		unhealthyServices := int64(0)
		for _, svc := range services {
			endpoints := fmt.Sprint(svc["endpoints"])
			if endpoints == "" || endpoints == "<nil>" || strings.HasPrefix(endpoints, "0") {
				unhealthyServices++
			}
		}
		out["unhealthyServices"] = unhealthyServices
	} else {
		logger.Printf("[gateway] 概览统计异常 Service 失败: %v", err)
		partial = true
	}
	if cluster != "" {
		// 集群列表资源以 name 作为标识，不适用 cluster JSON 字段筛选。
		out["clusters"] = 1
	}
	// partial=true 表示有后端模块未在预算时间内返回，前端应提示“部分数据不可用”而不是把缺失当作 0。
	out["partial"] = partial
	response.OK(c, out)
}
