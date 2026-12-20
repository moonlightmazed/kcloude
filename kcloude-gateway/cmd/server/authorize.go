package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-api/kitex_gen/common"
	"kcloude/kcloude-common/response"
)

// readOnlyPostActions 走 POST 但只读取信息的动作，允许非管理员调用。
var readOnlyPostActions = map[string]bool{
	"yaml":         true,
	"logs":         true,
	"events":       true,
	"terminal":     true,
	"diff":         true,
	"values":       true,
	"history":      true,
	"test":         true,
	"report":       true,
	"related-logs": true,
	"tls":          true,
	"selfcheck":    true,
}

// developerWritePrefixes 是 developer 角色允许写的业务模块。
var developerWritePrefixes = []string{
	"/api/workload/",
	"/api/network/",
	"/api/storage/",
	"/api/config/",
	"/api/ops/",
	"/api/delivery/",
	"/api/operation/",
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

func isViewer(u *common.UserInfo) bool {
	return hasAnyRole(u, "viewer", "readonly")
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
		if strings.EqualFold(strings.TrimSpace(role), "viewer") || strings.EqualFold(strings.TrimSpace(role), "readonly") {
			continue
		}
		if roleAllowsModuleWrite(role, module) {
			return true
		}
	}
	return false
}

func roleAllowsModuleWrite(role, module string) bool {
	role = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(role), "只读", ""), "读写", ""))
	aliases := modulePermissionAliases[module]
	for _, alias := range aliases {
		if strings.Contains(role, strings.ToLower(alias)) {
			return true
		}
	}
	return false
}

func roleAllowsWrite(u *common.UserInfo) bool {
	if isAdmin(u) || isDeveloper(u) {
		return true
	}
	for _, role := range u.Roles {
		lower := strings.ToLower(strings.TrimSpace(role))
		if lower == "viewer" || lower == "readonly" || strings.Contains(lower, "只读") || strings.Contains(lower, "read") && !strings.Contains(lower, "读写") && !strings.Contains(lower, "write") {
			continue
		}
		return true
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

// restrictedClusters 解析用户的集群白名单；返回 restricted=false 表示可访问全部集群。
func restrictedClusters(u *common.UserInfo) (map[string]bool, bool) {
	if u == nil {
		return nil, true
	}
	raw := strings.TrimSpace(u.Clusters)
	if raw == "" || raw == "全部" || raw == "*" || raw == "all" {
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
func isClusterScopedPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 3 || parts[0] != "api" {
		return false
	}
	module, resource := parts[1], parts[2]
	if module == "cluster" {
		return resource == "nodes" || resource == "ops"
	}
	switch module {
	case "workload", "network", "storage", "config", "observability", "ops", "delivery", "operation":
		return true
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

	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		c.Next(ctx)
		return
	}
	if method == http.MethodPut && path == "/api/security/profile" {
		c.Next(ctx)
		return
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/api/security/profile/mfa/") {
		c.Next(ctx)
		return
	}
	if method == http.MethodPost && path == "/api/security/profile/logout" {
		c.Next(ctx)
		return
	}
	if method == http.MethodPost && isReadOnlyPostAction(path) {
		c.Next(ctx)
		return
	}
	if isAdmin(u) {
		c.Next(ctx)
		return
	}
	// 集群导入 kubeconfig 属于敏感操作，仅管理员可执行。
	if path == "/api/cluster/import-kubeconfig" {
		response.Fail(c, http.StatusForbidden, "需要管理员权限")
		c.Abort()
		return
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	module := ""
	if len(parts) >= 2 && parts[0] == "api" {
		module = parts[1]
	}
	if module != "" && moduleWriteAllowed(u, module) {
		// 安全模块的系统级写操作仍然要求管理员；业务模块按 developer/自定义角色权限放行。
		if module != "security" && module != "system" {
			c.Next(ctx)
			return
		}
	}
	response.Fail(c, http.StatusForbidden, "当前角色无权执行该操作")
	c.Abort()
}
