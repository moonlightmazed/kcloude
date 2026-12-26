package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

type kubeconfigVerifyResult struct {
	Username    string
	ClusterID   string
	ClusterName string
}

func (gw *Gateway) kubeconfigHTTPClient() *http.Client {
	if gw.HTTP != nil {
		return gw.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func bearerFromHeader(header string) string {
	header = strings.TrimSpace(header)
	if len(header) >= 7 && strings.EqualFold(header[:7], "Bearer ") {
		return strings.TrimSpace(header[7:])
	}
	return ""
}

func (gw *Gateway) verifyKubeconfigToken(ctx context.Context, rawToken, clusterID string) (*kubeconfigVerifyResult, int, error) {
	target := strings.TrimRight(gw.Services["system"], "/")
	if target == "" {
		return nil, http.StatusServiceUnavailable, fmt.Errorf("system service not configured")
	}
	payload, _ := json.Marshal(map[string]string{"token": rawToken, "clusterId": clusterID})
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target+"/internal/verify-kubeconfig-token", bytes.NewReader(payload))
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := gw.kubeconfigHTTPClient().Do(req)
	if err != nil {
		return nil, http.StatusServiceUnavailable, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	var parsed struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Username    string `json:"username"`
			ClusterID   string `json:"clusterId"`
			ClusterName string `json:"clusterName"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("解析 kubeconfig Token 校验结果失败")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || parsed.Code == http.StatusUnauthorized || parsed.Code == http.StatusForbidden {
		message := strings.TrimSpace(parsed.Message)
		if message == "" {
			message = "kubeconfig Token 无效或已过期"
		}
		return nil, http.StatusUnauthorized, fmt.Errorf("%s", message)
	}
	if resp.StatusCode >= 400 || parsed.Code != 0 {
		message := strings.TrimSpace(parsed.Message)
		if message == "" {
			message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, http.StatusBadGateway, fmt.Errorf("%s", message)
	}
	if strings.TrimSpace(parsed.Data.Username) == "" || parsed.Data.ClusterID != clusterID {
		return nil, http.StatusUnauthorized, fmt.Errorf("kubeconfig Token 与集群不匹配")
	}
	return &kubeconfigVerifyResult{
		Username:    parsed.Data.Username,
		ClusterID:   parsed.Data.ClusterID,
		ClusterName: parsed.Data.ClusterName,
	}, http.StatusOK, nil
}

func (gw *Gateway) authorizeKubeconfigAccess(ctx context.Context, username, clusterName string) (*rbacDecision, error) {
	target := strings.TrimRight(gw.Services["auth"], "/")
	if target == "" {
		target = strings.TrimRight(gw.Services["security"], "/")
	}
	if target == "" {
		return nil, fmt.Errorf("auth service not configured")
	}
	payload, _ := json.Marshal(map[string]any{
		"actor":  username,
		"method": http.MethodPost,
		// The self-service kubeconfig probe is granted by any CRTB/PRTB
		// membership. Actual Kubernetes verbs are enforced downstream with
		// impersonation, so a Project member is not required to hold a
		// cluster-wide business role.
		"path":      "/api/cluster/clusters/self/generateKubeconfig",
		"cluster":   clusterName,
		"namespace": "",
		"projectId": 0,
	})
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target+"/internal/rbac/authorize", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := gw.kubeconfigHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	var parsed struct {
		Code    int          `json:"code"`
		Message string       `json:"message"`
		Data    rbacDecision `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析 RBAC 响应失败: %w", err)
	}
	if resp.StatusCode >= 300 || parsed.Code != 0 {
		return nil, fmt.Errorf("RBAC 服务返回错误: %s", parsed.Message)
	}
	return &parsed.Data, nil
}

func (gw *Gateway) proxyKubeconfig(ctx context.Context, c *app.RequestContext) {
	clusterID := strings.TrimSpace(c.Param("clusterId"))
	rawToken := bearerFromHeader(string(c.GetHeader("Authorization")))
	if clusterID == "" || rawToken == "" {
		response.Fail(c, http.StatusUnauthorized, "kubeconfig Token 无效")
		return
	}
	verified, status, err := gw.verifyKubeconfigToken(ctx, rawToken, clusterID)
	if err != nil {
		response.Fail(c, status, err.Error())
		return
	}
	clusterName := strings.TrimSpace(verified.ClusterName)
	if clusterName == "" {
		response.Fail(c, http.StatusServiceUnavailable, "集群元数据缺少集群名称")
		return
	}
	decision, err := gw.authorizeKubeconfigAccess(ctx, verified.Username, clusterName)
	if err != nil {
		response.Fail(c, http.StatusServiceUnavailable, "权限服务暂不可用")
		return
	}
	if decision == nil || !decision.Allowed {
		reason := "当前用户无权访问该集群"
		if decision != nil && strings.TrimSpace(decision.Reason) != "" {
			reason = decision.Reason
		}
		response.Fail(c, http.StatusForbidden, reason)
		return
	}
	groups := []string{"system:authenticated"}
	seenGroups := map[string]bool{"system:authenticated": true}
	appendGroup := func(group string) {
		group = strings.TrimSpace(group)
		if group != "" && !seenGroups[group] {
			seenGroups[group] = true
			groups = append(groups, group)
		}
	}
	for _, group := range decision.Groups {
		appendGroup(group)
	}
	if decision.Admin {
		appendGroup("system:masters")
	}
	// Strip every client-supplied impersonation header before rebuilding it
	// from the token-bound user and request-time RBAC result.
	toDelete := make([]string, 0)
	c.Request.Header.VisitAll(func(name, _ []byte) {
		if strings.HasPrefix(strings.ToLower(string(name)), "impersonate-") {
			toDelete = append(toDelete, string(name))
		}
	})
	for _, name := range toDelete {
		c.Request.Header.Del(name)
	}

	targetService := strings.TrimRight(gw.Services["cluster"], "/")
	base, err := url.Parse(targetService)
	if err != nil || base.Host == "" {
		response.Fail(c, http.StatusServiceUnavailable, "集群服务地址无效")
		return
	}
	rawPath := string(c.Request.URI().Path())
	prefix := "/k8s/clusters/" + clusterID
	downstream := strings.TrimPrefix(rawPath, prefix)
	if downstream == "" {
		downstream = "/"
	} else if !strings.HasPrefix(downstream, "/") {
		downstream = "/" + downstream
	}
	query := string(c.Request.URI().QueryString())
	proxy := httputil.NewSingleHostReverseProxy(base)
	proxy.FlushInterval = -1
	proxy.Director = func(out *http.Request) {
		out.URL.Scheme = base.Scheme
		out.URL.Host = base.Host
		out.URL.Path = "/internal/k8s-proxy/" + url.PathEscape(clusterID) + downstream
		out.URL.RawPath = ""
		out.URL.RawQuery = query
		out.Host = base.Host
		out.Header.Del("Authorization")
		out.Header.Del("Cookie")
		out.Header.Set("Impersonate-User", verified.Username)
		for _, group := range groups {
			if strings.TrimSpace(group) != "" {
				out.Header.Add("Impersonate-Group", group)
			}
		}
		middleware.ApplyInternalHeaders(out.Header, config.InternalToken(), config.JWTSecret())
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, proxyErr error) {
		http.Error(w, "集群连接失败", http.StatusBadGateway)
	}
	adaptor.HertzHandler(proxy)(ctx, c)
}
