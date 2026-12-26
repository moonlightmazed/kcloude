package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"kcloude/kcloude-api/kitex_gen/common"
)

func TestRoleAllowsModuleWrite(t *testing.T) {
	cases := []struct {
		role   string
		module string
		want   bool
	}{
		{"生产集群只读", "cluster", false},
		{"集群只读(生产)", "cluster", false},
		{"生产集群读写", "cluster", true},
		{"network-viewer", "network", false},
		{"network-readonly", "network", false},
		{"Network Read Only", "network", false},
		{"存储运维", "storage", true},
		{"工作负载读写", "workload", true},
		{"工作负载只读", "workload", false},
		{"审计", "cluster", false},
		{"运维", "ops", true},
		{"", "ops", false},
	}
	for _, tc := range cases {
		if got := roleAllowsModuleWrite(tc.role, tc.module); got != tc.want {
			t.Errorf("roleAllowsModuleWrite(%q, %q) = %v, want %v", tc.role, tc.module, got, tc.want)
		}
	}
}

func TestModuleWriteAllowedCustomRoles(t *testing.T) {
	readOnly := &common.UserInfo{Username: "u1", Roles: []string{"生产集群只读"}}
	if moduleWriteAllowed(readOnly, "cluster") {
		t.Fatal("只读自定义角色不应获得集群模块写权限")
	}
	writer := &common.UserInfo{Username: "u2", Roles: []string{"生产集群读写"}}
	if !moduleWriteAllowed(writer, "cluster") {
		t.Fatal("读写自定义角色应获得集群模块写权限")
	}
	// 自定义角色只对角色名中声明的模块可写。
	if moduleWriteAllowed(writer, "workload") {
		t.Fatal("集群读写角色不应获得工作负载模块写权限")
	}
}

func TestIsClusterScopedPath(t *testing.T) {
	scoped := []string{
		"/api/cluster/nodes", "/api/cluster/ops", "/api/workload/yaml", "/api/workload/namespaces",
		"/api/workload/helm-operations", "/api/network/controllers",
		"/api/operation/cost-rows", "/api/observability/alert-events",
		"/api/observability/stacks", "/api/observability/monitoring/query",
		"/api/observability/events", "/api/observability/logs",
	}
	for _, path := range scoped {
		if !isClusterScopedPath(path) {
			t.Errorf("isClusterScopedPath(%q) = false, want true", path)
		}
	}
	unscoped := []string{
		"/api/cluster/clusters", "/api/operation/invoices", "/api/operation/tickets",
		"/api/operation/metering/refresh", "/api/security/users", "/api/system/settings",
		"/api/workload/catalog-repos", "/api/workload/catalog-repos/catalog-a/info",
		"/api/fleet/git-repos", "/api/fleet/workspaces", "/api/fleet/fleet-settings",
	}
	for _, path := range unscoped {
		if isClusterScopedPath(path) {
			t.Errorf("isClusterScopedPath(%q) = true, want false", path)
		}
	}
}

func TestGatewayObservabilityRequiresClusterAndPassesNamespace(t *testing.T) {
	requests := make(chan map[string]any, 4)
	security := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		payload := map[string]any{}
		_ = json.Unmarshal(raw, &payload)
		requests <- payload
		allowed := payload["namespace"] == "team-a" && payload["cluster"] == "local"
		decision := map[string]any{
			"allowed": allowed, "clusters": []string{"local"},
			"namespaces": []string{"team-a"}, "allNamespaces": false,
			"reason": "当前账号无权访问目标资源或集群/项目范围",
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok", "data": decision})
	}))
	defer security.Close()
	licenseGate = licenseGateCache{status: "", checked: time.Now()}
	gw := &Gateway{
		Services: map[string]string{"security": security.URL, "system": ""},
		HTTP:     &http.Client{Timeout: 2 * time.Second},
	}
	h := server.Default()
	h.GET("/api/observability/monitoring/query",
		func(ctx context.Context, c *app.RequestContext) {
			c.Set("user", &common.UserInfo{Username: "project-user", Roles: []string{"developer"}, Clusters: "local"})
			gw.authorize(ctx, c)
		},
		func(_ context.Context, c *app.RequestContext) {
			c.String(http.StatusOK, "ok")
		},
	)

	missing := ut.PerformRequest(h.Engine, http.MethodGet, "/api/observability/monitoring/query", nil)
	if missing.Code != http.StatusForbidden {
		t.Fatalf("missing cluster status = %d, want 403", missing.Code)
	}
	select {
	case payload := <-requests:
		t.Fatalf("missing cluster must be rejected before Auth RBAC call: %#v", payload)
	default:
	}

	allowed := ut.PerformRequest(h.Engine, http.MethodGet, "/api/observability/monitoring/query?cluster=local&namespace=team-a", nil)
	if allowed.Code != http.StatusOK {
		t.Fatalf("allowed status = %d body=%s", allowed.Code, allowed.Body.String())
	}
	var payload map[string]any
	select {
	case payload = <-requests:
	case <-time.After(time.Second):
		t.Fatal("Auth RBAC request was not sent")
	}
	if payload["cluster"] != "local" || payload["namespace"] != "team-a" || payload["actor"] != "project-user" {
		t.Fatalf("RBAC payload = %#v", payload)
	}

	denied := ut.PerformRequest(h.Engine, http.MethodGet, "/api/observability/monitoring/query?cluster=local&namespace=team-b", nil)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("out-of-scope namespace status = %d, want 403", denied.Code)
	}
}

func TestRestrictedClusters(t *testing.T) {
	allowed, restricted := restrictedClusters(&common.UserInfo{Clusters: "prod, staging"})
	if !restricted || len(allowed) != 2 || !allowed["prod"] || !allowed["staging"] {
		t.Fatalf("restrictedClusters 解析白名单错误: %v %v", allowed, restricted)
	}
	if _, restricted := restrictedClusters(&common.UserInfo{Clusters: "All"}); restricted {
		t.Fatal("All 应视为不受限")
	}
}

func TestMFAEnrollmentPath(t *testing.T) {
	allowed := [][2]string{
		{"GET", "/api/security/profile"},
		{"PUT", "/api/security/profile"},
		{"POST", "/api/security/profile/mfa/setup"},
		{"POST", "/api/security/profile/mfa/enable"},
		{"POST", "/api/security/profile/logout"},
	}
	for _, c := range allowed {
		if !mfaEnrollmentPath(c[0], c[1]) {
			t.Errorf("mfaEnrollmentPath(%q, %q) = false, want true", c[0], c[1])
		}
	}
	denied := [][2]string{
		{"GET", "/api/workload/pods"}, {"POST", "/api/security/profile/password"}, {"GET", "/api/cluster/clusters"},
	}
	for _, c := range denied {
		if mfaEnrollmentPath(c[0], c[1]) {
			t.Errorf("mfaEnrollmentPath(%q, %q) = true, want false", c[0], c[1])
		}
	}
}

func TestWorkspaceForAuthorization(t *testing.T) {
	cases := []struct {
		query string
		body  string
		want  string
	}{
		{"team-a", `{}`, "team-a"},
		{"", `{"workspace":" team-b "}`, "team-b"},
		{"team-a", `{"workspace":"team-b"}`, "team-a"},
		{"", `not-json`, ""},
		{"", `{}`, ""},
	}
	for _, tc := range cases {
		if got := workspaceForAuthorization(tc.query, []byte(tc.body)); got != tc.want {
			t.Errorf("workspaceForAuthorization(%q, %q) = %q, want %q", tc.query, tc.body, got, tc.want)
		}
	}
}
