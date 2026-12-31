package rbac

import "testing"

func TestSystemAccountActionAllowlist(t *testing.T) {
	if !IsSystemAccount("system://cluster-a") || IsSystemAccount("alice") {
		t.Fatal("系统账号前缀识别错误")
	}
	cases := []struct {
		method string
		path   string
		allow  bool
	}{
		{"GET", "/api/workload/deployments?cluster=a", true},
		{"POST", "/api/workload/helm-apps?cluster=a", true},
		{"POST", "/api/cluster/clusters/1/upgradeKubernetes", true},
		{"GET", "/api/system/settings", false},
		{"POST", "/api/security/users", false},
		{"POST", "/api/provisioning/clusters", false},
		{"GET", "/api/overview", false},
		{"GET", "/api/cluster/import-kubeconfig", false},
		{"GET", "/unknown/path", false},
	}
	for _, tc := range cases {
		perm := PermissionForRequest(tc.method, tc.path)
		allowed, reason := systemAccountActionAllowed(tc.path, perm)
		if allowed != tc.allow {
			t.Errorf("%s %s allowed=%v want=%v reason=%q perm=%#v", tc.method, tc.path, allowed, tc.allow, reason, perm)
		}
	}
	// 全局范围动作即使在允许前缀内也必须拒绝
	if allowed, _ := systemAccountActionAllowed("/api/cluster/certificates", PermissionForRequest("GET", "/api/cluster/certificates")); allowed {
		t.Fatal("全局范围动作不应被系统账号白名单放行")
	}
	if allowed, _ := systemAccountActionAllowed("/api/workload/deployments", permission{Resource: "deployments", Verb: "unknownverb", Scope: ScopeCluster}); allowed {
		t.Fatal("未知动作不应被系统账号白名单放行")
	}
}
