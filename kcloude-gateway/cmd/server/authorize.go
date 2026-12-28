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

	"kcloude/kcloude-api/kitex_gen/common"
	"kcloude/kcloude-common/auth"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

// StatusMFARequired 表示平台强制 MFA 而用户尚未绑定，只能访问个人中心完成绑定。
const StatusMFARequired = auth.StatusMFARequired

// readOnlyPostActions 走 POST 但只读取信息的动作，允许非管理员调用。
// 有副作用或可能暴露敏感内容的动作（terminal/values/diff 等）不在此列，需要对应模块的写权限。
var readOnlyPostActions = map[string]bool{
	"yaml":                 true,
	"logs":                 true,
	"events":               true,
	"history":              true,
	"test":                 true,
	"report":               true,
	"related-logs":         true,
	"tls":                  true,
	"selfcheck":            true,
	"data":                 true,
	"references":           true,
	"info":                 true,
	"downloadLatestReport": true,
	"downloadAllReports":   true,
}

// developerWritePrefixes 是 developer 角色允许写的业务模块。
var developerWritePrefixes = []string{
	"/api/workload/",
	"/api/network/",
	"/api/storage/",
	"/api/config/",
	"/api/ops/",
	"/api/operation/",
}

// adminOnlyReadPrefixes 中的只读接口仅管理员可访问，避免普通用户枚举用户、角色、检查项与令牌信息。
var adminOnlyReadPrefixes = []string{
	"/api/security/users",
	"/api/security/roles",
	"/api/security/tenants",
	"/api/system/tokens",
	"/api/system/webhook-config",
	"/api/system/settings/",
	"/api/cluster/certificates",
}

func hasAnyRole(u *common.UserInfo, names ...string) bool {
	if u == nil {
		return false
	}
	for _, role := range u.Roles {
		for _, name := range names {
			if strings.EqualFold(strings.TrimSpace(role), name) {
				return true
			}
		}
	}
	return false
}

func isAdmin(u *common.UserInfo) bool {
	return hasAnyRole(u, "platform-admin", "admin")
}

func isDeveloper(u *common.UserInfo) bool {
	return hasAnyRole(u, "developer")
}

var modulePermissionAliases = map[string][]string{
	"cluster":       {"cluster", "集群"},
	"workload":      {"workload", "工作负载"},
	"network":       {"network", "网络"},
	"storage":       {"storage", "存储"},
	"config":        {"config", "配置"},
	"observability": {"observability", "可观测性", "监控"},
	"ops":           {"ops", "运维", "容灾"},
	"delivery":      {"delivery", "应用交付", "发布"},
	"operation":     {"operation", "运营", "账单", "工单"},
}

// readOnlyRoleMarkers 是自定义角色名中表示只读的字样；命中的角色永不获得写权限。
var readOnlyRoleMarkers = []string{"只读", "readonly", "read-only", "read only", "reader", "viewer", "访客", "观察"}

// roleIsReadOnly 判断自定义角色名是否声明为只读。
func roleIsReadOnly(role string) bool {
	role = strings.ToLower(strings.TrimSpace(role))
	for _, marker := range readOnlyRoleMarkers {
		if strings.Contains(role, marker) {
			return true
		}
	}
	return false
}

// moduleWriteAllowed 判断自定义角色（按角色名中的模块名约定）是否可写该模块。
func moduleWriteAllowed(u *common.UserInfo, module string) bool {
	if isAdmin(u) {
		return true
	}
	if isDeveloper(u) {
		for _, prefix := range developerWritePrefixes {
			if strings.HasPrefix("/api/"+module+"/", prefix) {
				return true
			}
		}
	}
	for _, role := range u.Roles {
		role = strings.TrimSpace(role)
		if role == "" || isDeveloper(u) && strings.EqualFold(role, "developer") {
			continue
		}
		if roleAllowsModuleWrite(role, module) {
			return true
		}
	}
	return false
}

// roleAllowsModuleWrite 按角色名约定判断写权限：角色名包含模块名且未声明只读（如「工作负载读写」）即可写。
func roleAllowsModuleWrite(role, module string) bool {
	if roleIsReadOnly(role) {
		return false
	}
	role = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(role), "读写", ""))
	aliases := modulePermissionAliases[module]
	for _, alias := range aliases {
		if strings.Contains(role, strings.ToLower(alias)) {
			return true
		}
	}
	return false
}

func isReadOnlyPostAction(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) != 5 || parts[0] != "api" || parts[1] == "" || parts[2] == "" || parts[3] == "" {
		return false
	}
	return readOnlyPostActions[parts[4]]
}

func hasAnyPrefix(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// mfaEnrollmentPath 判断是否为绑定 MFA 期间唯一允许访问的个人中心接口。
func mfaEnrollmentPath(method, path string) bool {
	if (method == http.MethodGet || method == http.MethodPut) && path == "/api/security/profile" {
		return true
	}
	return method == http.MethodPost &&
		(strings.HasPrefix(path, "/api/security/profile/mfa/") || path == "/api/security/profile/logout")
}

// restrictedClusters 解析用户的集群白名单；返回 restricted=false 表示可访问全部集群。
func restrictedClusters(u *common.UserInfo) (map[string]bool, bool) {
	if u == nil {
		return nil, true
	}
	raw := strings.TrimSpace(u.Clusters)
	if raw == "" || raw == "全部" || raw == "*" || strings.EqualFold(raw, "all") {
		return nil, false
	}
	allowed := map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	}) {
		if c := strings.TrimSpace(part); c != "" {
			allowed[c] = true
		}
	}
	if len(allowed) == 0 {
		return nil, false
	}
	return allowed, true
}

// isClusterScopedPath 判断请求是否作用于某个具体集群的数据。
// 集群范围必须与前端 isClusterScoped 保持一致，否则集群受限用户会因缺少 cluster 参数被拒绝。
func isClusterScopedPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 3 || parts[0] != "api" {
		return false
	}
	module, resource := parts[1], parts[2]
	if module == "cluster" {
		return resource == "nodes" || resource == "ops"
	}
	if module == "workload" && resource == "catalog-repos" {
		return false
	}
	if module == "ops" && (resource == "resource-sets" || resource == "platform-backups" || resource == "platform-restores") {
		return false
	}
	switch module {
	case "workload", "network", "storage", "config", "observability", "ops", "delivery":
		return true
	case "operation":
		// 账单、工单与计量刷新是平台级操作；只有成本行归属具体集群。
		return resource == "cost-rows"
	}
	return false
}

func bodyCluster(c *app.RequestContext) string {
	raw, err := c.Body()
	if err != nil || len(raw) == 0 {
		return ""
	}
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	if v, ok := body["cluster"]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return ""
}

// authorize 在认证之后执行基于角色的最小授权：
//   - 管理员可执行全部操作；
//   - 所有登录用户可读取（GET）及执行只读动作 POST，可修改个人资料；
//   - developer 可写常规业务模块；
//   - 其余角色默认只读；用户/角色/系统设置/开放 API 等敏感模块仅管理员可写。
func (gw *Gateway) authorize(ctx context.Context, c *app.RequestContext) {
	user, _ := c.Get("user")
	u, _ := user.(*common.UserInfo)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未获取到登录用户")
		c.Abort()
		return
	}
	method := strings.ToUpper(string(c.Request.Method()))
	path := string(c.Request.URI().Path())

	// 许可证过期时仅保留更换许可证的接口与登录，其余请求拒绝。
	if path != "/api/system/license" && gw.licenseExpired(ctx) {
		response.Fail(c, http.StatusForbidden, "平台许可证已过期，请联系管理员更新许可证")
		c.Abort()
		return
	}

	// 集群级数据访问控制：受限用户只能访问 clusters 字段中列出的集群。
	if allowed, restricted := restrictedClusters(u); restricted && isClusterScopedPath(path) {
		cluster := strings.TrimSpace(string(c.Query("cluster")))
		if cluster == "" {
			response.Fail(c, http.StatusForbidden, "访问该资源需要指定 cluster 参数")
			c.Abort()
			return
		}
		if !allowed[cluster] {
			response.Fail(c, http.StatusForbidden, "当前账号无权访问集群 "+cluster)
			c.Abort()
			return
		}
		if method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch {
			if bc := bodyCluster(c); bc != "" && bc != "<nil>" && !allowed[bc] {
				response.Fail(c, http.StatusForbidden, "请求中的集群 "+bc+" 不在当前账号可访问范围内")
				c.Abort()
				return
			}
		}
	}

	// 平台强制 MFA 且用户尚未绑定：只放行个人中心相关接口。
	if u.Status == StatusMFARequired && !mfaEnrollmentPath(method, path) {
		response.Fail(c, http.StatusForbidden, "平台要求绑定多因素认证（MFA），请先在个人中心完成绑定")
		c.Abort()
		return
	}

	decision, err := gw.authorizeRBAC(ctx, u, method, path, c)
	if err != nil {
		logger.Printf("[gateway] RBAC 授权服务调用失败: %v", err)
		response.Fail(c, http.StatusServiceUnavailable, "权限服务暂不可用")
		c.Abort()
		return
	}
	if !decision.Allowed {
		reason := decision.Reason
		if reason == "" {
			reason = "当前角色无权执行该操作"
		}
		response.Fail(c, http.StatusForbidden, reason)
		c.Abort()
		return
	}
	c.Set("rbacDecision", decision)
	c.Next(ctx)
}

type rbacDecision struct {
	Allowed       bool     `json:"allowed"`
	Admin         bool     `json:"admin"`
	AllClusters   bool     `json:"allClusters"`
	Clusters      []string `json:"clusters"`
	AllNamespaces bool     `json:"allNamespaces"`
	Namespaces    []string `json:"namespaces"`
	Groups        []string `json:"groups"`
	Reason        string   `json:"reason"`
}

func (gw *Gateway) authorizeRBAC(ctx context.Context, u *common.UserInfo, method, path string, c *app.RequestContext) (*rbacDecision, error) {
	target := strings.TrimRight(gw.Services["security"], "/")
	if target == "" {
		return nil, fmt.Errorf("security service not configured")
	}
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		cluster = bodyCluster(c)
	}
	namespace := strings.TrimSpace(string(c.Query("namespace")))
	if namespace == "" {
		namespace = bodyField(c, "namespace")
	}
	projectID := bodyField(c, "projectId")
	if projectID == "" {
		projectID = strings.TrimSpace(string(c.Query("projectId")))
	}
	var projectIDValue uint64
	_, _ = fmt.Sscan(projectID, &projectIDValue)
	rawBody, _ := c.Body()
	payload, _ := json.Marshal(map[string]any{
		"actor":          u.Username,
		"legacyRoles":    u.Roles,
		"legacyClusters": u.Clusters,
		"method":         method,
		"path":           path,
		"cluster":        cluster,
		"namespace":      namespace,
		"projectId":      projectIDValue,
		"workspace":      workspaceForAuthorization(string(c.Query("workspace")), rawBody),
	})
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target+"/internal/rbac/authorize", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := gw.HTTP.Do(req)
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

func workspaceForAuthorization(query string, rawBody []byte) string {
	if workspace := strings.TrimSpace(query); workspace != "" {
		return workspace
	}
	if len(rawBody) == 0 {
		return ""
	}
	body := map[string]any{}
	if json.Unmarshal(rawBody, &body) != nil || body == nil {
		return ""
	}
	value, ok := body["workspace"]
	if !ok || value == nil {
		return ""
	}
	workspace := strings.TrimSpace(fmt.Sprint(value))
	if workspace == "<nil>" {
		return ""
	}
	return workspace
}

func bodyField(c *app.RequestContext, key string) string {
	raw, err := c.Body()
	if err != nil || len(raw) == 0 {
		return ""
	}
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	if v, ok := body[key]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return ""
}
