package rbac

import (
	"net/http"
	"testing"
)

func TestP10PermissionMappings(t *testing.T) {
	cases := []struct {
		method, path string
		resource     string
		verb         string
		scope        string
	}{
		{http.MethodGet, "/api/workload/cluster-tools", "clustertools", "get", ScopeCluster},
		{http.MethodGet, "/api/workload/cluster-tools/istio/values-schema", "clustertools", "get", ScopeCluster},
		{http.MethodPost, "/api/workload/cluster-tools/install", "clustertools", "update", ScopeCluster},
		{http.MethodPost, "/api/workload/cluster-tools/upgrade", "clustertools", "update", ScopeCluster},
		{http.MethodPost, "/api/workload/cluster-tools/istio/configure", "clustertools", "update", ScopeCluster},
		{http.MethodPost, "/api/workload/cluster-tools/uninstall", "clustertools", "delete", ScopeCluster},
		{http.MethodPost, "/api/workload/cluster-tools/remove-crds", "clustertools", "delete", ScopeCluster},
		{http.MethodPost, "/api/workload/cluster-tools/neuvector/launch", "clustertools", "update", ScopeCluster},
		{http.MethodGet, "/api/network/istio-virtual-services", "istiovirtualservices", "list", ScopeProject},
		{http.MethodPost, "/api/network/istio-virtual-services", "istiovirtualservices", "create", ScopeProject},
		{http.MethodPut, "/api/network/istio-destination-rules/dr-1", "istiodestinationrules", "update", ScopeProject},
		{http.MethodGet, "/api/config/gatekeeper-templates", "gatekeepertemplates", "list", ScopeCluster},
		{http.MethodPost, "/api/config/gatekeeper-constraints", "gatekeeperconstraints", "create", ScopeCluster},
		{http.MethodPut, "/api/config/gatekeeper-constraints/K8sRequiredLabels/require-owner", "gatekeeperconstraints", "update", ScopeCluster},
		{http.MethodDelete, "/api/config/gatekeeper-constraints/K8sRequiredLabels/require-owner", "gatekeeperconstraints", "delete", ScopeCluster},
	}
	for _, tc := range cases {
		got := PermissionForRequest(tc.method, tc.path)
		if got.Resource != tc.resource || got.Verb != tc.verb || got.Scope != tc.scope {
			t.Errorf("%s %s => %+v, want %s/%s/%s", tc.method, tc.path, got, tc.resource, tc.verb, tc.scope)
		}
	}
}

func TestP10ClusterMemberReadToolsAndGatekeeper(t *testing.T) {
	templates := map[string]RoleTemplate{}
	for _, template := range DefaultRoleTemplates() {
		templates[template.Name] = template
	}
	member := templates["cluster-member"]
	if member.Name == "" {
		t.Fatal("缺少内置角色 cluster-member")
	}
	for _, resource := range []string{"clustertools", "gatekeepertemplates", "gatekeeperconstraints"} {
		if !matchesRule(member.Rules, resource, "list") {
			t.Errorf("cluster-member 应可读取 %s", resource)
		}
		if matchesRule(member.Rules, resource, "update") {
			t.Errorf("cluster-member 不应可更新 %s", resource)
		}
	}
	owner := templates["cluster-owner"]
	for _, resource := range []string{"clustertools", "gatekeepertemplates", "gatekeeperconstraints", "istiovirtualservices", "istiodestinationrules"} {
		if !matchesRule(owner.Rules, resource, "update") {
			t.Errorf("cluster-owner 应可管理 %s", resource)
		}
	}
}
