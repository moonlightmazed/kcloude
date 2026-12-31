package rbac

import (
	"context"
	"testing"
)

func TestGuestRolePermissions(t *testing.T) {
	var guest *GlobalRole
	for _, role := range DefaultGlobalRoles() {
		if role.Name == "guest" {
			copy := role
			guest = &copy
			break
		}
	}
	if guest == nil {
		t.Fatal("缺少 guest 内置全局角色")
	}
	for _, resource := range []string{"clusters", "deployments", "settings", "users", "auditlogs"} {
		if !matchesRule(guest.Rules, resource, "get") || !matchesRule(guest.Rules, resource, "list") {
			t.Errorf("guest 应可查看 %s", resource)
		}
	}
	for _, resource := range []string{"deployments", "services", "configmaps", "clusters", "projects"} {
		if !matchesRule(guest.Rules, resource, "create") {
			t.Errorf("guest 应可添加 %s", resource)
		}
	}
	for _, resource := range []string{"users", "globalroles", "globalrolebindings", "settings", "features", "tokens", "authconfigs"} {
		if matchesRule(guest.Rules, resource, "create") {
			t.Errorf("guest 不应可添加敏感资源 %s", resource)
		}
	}
	for _, verb := range []string{"update", "delete"} {
		for _, resource := range []string{"deployments", "clusters", "settings"} {
			if matchesRule(guest.Rules, resource, verb) {
				t.Errorf("guest 不应可 %s %s", verb, resource)
			}
		}
	}
}

func TestGuestAuthorizeDeniesModifyDeleteAndSelfWrites(t *testing.T) {
	cases := []AuthorizeRequest{
		{Actor: "guest", Method: "DELETE", Path: "/api/workload/deployments/1"},
		{Actor: "guest", Method: "PUT", Path: "/api/workload/deployments/1"},
		{Actor: "guest", Method: "POST", Path: "/api/workload/deployments/1/scale"},
		{Actor: "guest", Method: "PUT", Path: "/api/security/profile"},
		{Actor: "guest", Method: "POST", Path: "/api/security/profile/mfa/setup"},
	}
	for _, req := range cases {
		decision, err := Authorize(context.Background(), nil, req)
		if err != nil {
			t.Fatalf("Authorize(%s %s): %v", req.Method, req.Path, err)
		}
		if decision.Allowed {
			t.Errorf("%s %s 应拒绝游客", req.Method, req.Path)
		}
	}
	if !IsGuestActor(" Guest ") || IsGuestActor("admin") {
		t.Fatal("IsGuestActor 判断错误")
	}
	if !guestSelfRequestAllowed("POST", "/api/security/profile/logout") || !guestSelfRequestAllowed("GET", "/api/security/profile") {
		t.Fatal("游客应允许查看个人资料与退出登录")
	}
	if guestSelfRequestAllowed("PUT", "/api/security/profile") {
		t.Fatal("游客不应允许修改个人资料")
	}
}
