package rbac

import (
	"database/sql"
	"testing"
)

func TestRestrictedAdminMatrixAndGlobalNamespaceAccess(t *testing.T) {
	templates := map[string]RoleTemplate{}
	for _, role := range DefaultRoleTemplates() {
		templates[role.Name] = role
	}
	globalRoles := map[string]GlobalRole{}
	for _, role := range DefaultGlobalRoles() {
		globalRoles[role.Name] = role
	}
	restricted, ok := globalRoles["restricted-admin"]
	if !ok {
		t.Fatal("缺少 restricted-admin GlobalRole")
	}
	// 业务资源可管理，但全局管理员、角色与用户写操作必须拒绝
	for _, tc := range []struct {
		resource string
		verb     string
		allow    bool
	}{
		{"clusters", "update", true},
		{"deployments", "delete", true},
		{"settings", "update", true},
		{"users", "list", true},
		{"users", "create", false},
		{"users", "delete", false},
		{"globalroles", "update", false},
		{"globalrolebindings", "create", false},
		{"roletemplates", "delete", false},
	} {
		if got := matchesRule(restricted.Rules, tc.resource, tc.verb); got != tc.allow {
			t.Errorf("restricted-admin %s/%s = %v, want %v", tc.resource, tc.verb, got, tc.allow)
		}
	}
	// 全局角色规则包含命名空间级资源时，应视为全局匹配并返回 AllNamespaces
	perm := PermissionForRequest("POST", "/api/workload/deployments")
	if perm.Scope != ScopeProject {
		t.Fatalf("deployments scope = %s", perm.Scope)
	}
	if !matchesRule(restricted.Rules, perm.Resource, perm.Verb) {
		t.Fatal("restricted-admin 全局规则应匹配 deployments 写操作")
	}
	// GlobalRole.inheritedClusterRoles 聚合后的规则匹配
	rules, err := collectInheritedClusterRules([]string{"cluster-viewer", "missing-role"}, func(name string) ([]Rule, error) {
		if name == "missing-role" {
			return nil, sql.ErrNoRows
		}
		if name == "cluster-viewer" {
			return []Rule{{APIGroups: []string{"*"}, Resources: []string{"deployments"}, Verbs: []string{"get", "list"}}}, nil
		}
		return nil, sql.ErrNoRows
	})
	if err != nil {
		t.Fatalf("collectInheritedClusterRules: %v", err)
	}
	if !matchesRule(rules, "deployments", "list") || matchesRule(rules, "deployments", "delete") {
		t.Fatalf("继承 cluster-member 规则匹配错误: %#v", rules)
	}
}
