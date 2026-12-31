package rbac

import (
	"net/http"
	"strings"
	"testing"
)

func TestProviderIndependentPermissionMapping(t *testing.T) {
	cases := []struct {
		method, path string
		resource     string
		verb         string
		scope        string
	}{
		{"GET", "/api/workload/deployments", "deployments", "list", ScopeProject},
		{"GET", "/api/workload/deployments/1", "deployments", "get", ScopeProject},
		{"POST", "/api/workload/deployments/1/scale", "deployments", "update", ScopeProject},
		{"POST", "/api/workload/deployments/1/logs", "deployments", "get", ScopeProject},
		{"POST", "/api/config/secrets/1/references", "secrets", "get", ScopeProject},
		{"DELETE", "/api/workload/deployments/1", "deployments", "delete", ScopeProject},
		{"POST", "/api/cluster/import-kubeconfig", "clusters", "create", ScopeGlobal},
		{"POST", "/api/cluster/import", "clusters", "create", ScopeGlobal},
		{"POST", "/api/cluster/clusters/1/resetRegistration", "clusters", "update", ScopeCluster},
		{"POST", "/api/cluster/clusters/1/generateKubeconfig", "clusters", "get", ScopeCluster},
		{"POST", "/api/cluster/clusters/1/shellTicket", "clusters", "update", ScopeCluster},
		{"GET", "/api/cluster/clusters", "clusters", "list", ScopeCluster},
		{"GET", "/api/security/role-templates", "roletemplates", "list", ScopeGlobal},
		{"POST", "/api/security/project-namespaces", "namespaces", "create", ScopeProject},
		{"GET", "/api/system/settings", "settings", "list", ScopeGlobal},
		{"GET", "/api/security/profile", "profile", "get", ScopeSelf},
		{"POST", "/api/security/profile/mfa/setup", "profile", "update", ScopeSelf},
		{"GET", "/api/workload/catalog-repos", "catalog-repos", "list", ScopeGlobal},
		{"POST", "/api/workload/catalog-repos/catalog-a/refresh", "catalog-repos", "update", ScopeGlobal},
		{"POST", "/api/workload/catalog-repos/catalog-a/info", "catalog-repos", "get", ScopeGlobal},
		{"GET", "/api/workload/helm-operations", "helm-operations", "list", ScopeProject},
		{"POST", "/api/workload/helm-operations", "helm-operations", "create", ScopeProject},
		{"POST", "/api/workload/helm-operations/1/logs", "helm-operations", "get", ScopeProject},
		{"GET", "/api/fleet/git-repos", "fleet-gitrepos", "list", ScopeFleetWorkspace},
		{"POST", "/api/fleet/git-repos", "fleet-gitrepos", "create", ScopeFleetWorkspace},
		{"POST", "/api/fleet/git-repos/fleet-local/apps/sync", "fleet-gitrepos", "update", ScopeFleetWorkspace},
		{"GET", "/api/fleet/fleet-settings", "fleet-settings", "list", ScopeGlobal},
	}
	for _, tc := range cases {
		got := PermissionForRequest(tc.method, tc.path)
		if got.Resource != tc.resource || got.Verb != tc.verb || got.Scope != tc.scope {
			t.Errorf("%s %s => %+v, want resource=%s verb=%s scope=%s", tc.method, tc.path, got, tc.resource, tc.verb, tc.scope)
		}
	}
	if got := PermissionForRequest("POST", "/api/cluster/clusters/1/generateKubeconfig"); got.Verb != "get" || !got.SelfKubeconfig {
		t.Fatalf("cluster member self-service kubeconfig mapping = %+v, want clusters get", got)
	}
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/cluster/clusters/1/revokeKubeconfig"},
		{http.MethodGet, "/api/cluster/clusters/1/kubeconfigs"},
	} {
		got := PermissionForRequest(tc.method, tc.path)
		if got.Verb != "get" || got.Scope != ScopeCluster || !got.SelfKubeconfig {
			t.Fatalf("self-service kubeconfig mapping for %s %s = %+v", tc.method, tc.path, got)
		}
	}
}

func TestGenericKubernetesResourcePermissionMapping(t *testing.T) {
	cases := []struct {
		method, path string
		resource     string
		verb         string
	}{
		{http.MethodGet, "/api/k8s/resources/apps/v1/deployments", "deployments", "list"},
		{http.MethodGet, "/api/k8s/resources/core/v1/pods/pod-a", "pods", "get"},
		{http.MethodPatch, "/api/k8s/resources/apps/v1/deployments/web", "deployments", "update"},
		{http.MethodDelete, "/api/k8s/resources/apps/v1/deployments/web", "deployments", "delete"},
		{http.MethodPost, "/api/k8s/resources/apply", "k8sresources", "create"},
		{http.MethodPost, "/api/k8s/resources/diff", "k8sresources", "get"},
		{http.MethodGet, "/api/k8s/events", "events", "list"},
	}
	for _, tc := range cases {
		got := PermissionForRequest(tc.method, tc.path)
		if got.Resource != tc.resource || got.Verb != tc.verb || got.Scope != ScopeProject {
			t.Errorf("%s %s => %+v, want %s/%s project", tc.method, tc.path, got, tc.resource, tc.verb)
		}
	}
}

func TestTypedLiveResourcePermissionMapping(t *testing.T) {
	cases := []struct {
		method, path string
		resource     string
		verb         string
	}{
		{http.MethodGet, "/api/workload/replicasets", "replicasets", "list"},
		{http.MethodGet, "/api/storage/persistent-volumes", "persistentvolumes", "list"},
		{http.MethodDelete, "/api/storage/persistent-volumes/pv-a", "persistentvolumes", "delete"},
		{http.MethodPost, "/api/storage/snapshot-classes", "snapshotclasses", "create"},
		{http.MethodPut, "/api/config/poddisruptionbudgets/web", "poddisruptionbudgets", "update"},
		{http.MethodGet, "/api/config/limitranges", "limitranges", "list"},
		{http.MethodDelete, "/api/config/resourcequotas/team-quota", "resourcequotas", "delete"},
	}
	for _, tc := range cases {
		got := PermissionForRequest(tc.method, tc.path)
		if got.Resource != tc.resource || got.Verb != tc.verb || got.Scope != ScopeProject {
			t.Errorf("%s %s => %+v, want %s/%s project", tc.method, tc.path, got, tc.resource, tc.verb)
		}
	}
}

func TestObservabilityPermissionMapping(t *testing.T) {
	cases := []struct {
		method, path string
		resource     string
		verb         string
		scope        string
	}{
		{http.MethodGet, "/api/observability/stacks", "monitoringstacks", "list", ScopeCluster},
		{http.MethodPost, "/api/observability/stacks/install", "monitoringstacks", "update", ScopeCluster},
		{http.MethodPost, "/api/observability/stacks/uninstall", "monitoringstacks", "delete", ScopeCluster},
		{http.MethodPost, "/api/observability/stacks/remove-crds", "monitoringstacks", "delete", ScopeCluster},
		{http.MethodGet, "/api/observability/monitoring/query", "monitoringqueries", "get", ScopeProject},
		{http.MethodGet, "/api/observability/monitoring/query_range", "monitoringqueries", "get", ScopeProject},
		{http.MethodGet, "/api/observability/monitoring/overview", "monitoringqueries", "get", ScopeProject},
		{http.MethodGet, "/api/observability/prometheus-rules", "prometheusrules", "list", ScopeProject},
		{http.MethodPost, "/api/observability/prometheus-rules", "prometheusrules", "create", ScopeProject},
		{http.MethodGet, "/api/observability/service-monitors", "servicemonitors", "list", ScopeProject},
		{http.MethodGet, "/api/observability/pod-monitors", "podmonitors", "list", ScopeProject},
		{http.MethodGet, "/api/observability/alertmanager-configs", "alertmanagerconfigs", "list", ScopeProject},
		{http.MethodGet, "/api/observability/alertmanager/alerts", "alerts", "list", ScopeProject},
		{http.MethodPost, "/api/observability/alertmanager/silences", "alertmanagersilences", "create", ScopeProject},
		{http.MethodDelete, "/api/observability/alertmanager/silences/sil-1", "alertmanagersilences", "delete", ScopeProject},
		{http.MethodGet, "/api/observability/log-flows", "loggingflows", "list", ScopeProject},
		{http.MethodPost, "/api/observability/log-outputs", "loggingoutputs", "create", ScopeProject},
		{http.MethodGet, "/api/observability/cluster-log-flows", "clusterloggingflows", "list", ScopeCluster},
		{http.MethodPost, "/api/observability/cluster-log-outputs", "clusterloggingoutputs", "create", ScopeCluster},
		{http.MethodGet, "/api/observability/events", "events", "list", ScopeProject},
		{http.MethodPost, "/api/observability/stacks/configure", "monitoringstacks", "update", ScopeCluster},
		{http.MethodPost, "/api/observability/grafana/ticket", "monitoringqueries", "get", ScopeProject},
	}
	for _, tc := range cases {
		got := PermissionForRequest(tc.method, tc.path)
		if got.Resource != tc.resource || got.Verb != tc.verb || got.Scope != tc.scope {
			t.Errorf("%s %s => %+v, want resource=%s verb=%s scope=%s", tc.method, tc.path, got, tc.resource, tc.verb, tc.scope)
		}
	}
}

func TestProjectObservabilityRoleScopes(t *testing.T) {
	templates := map[string]RoleTemplate{}
	for _, role := range DefaultRoleTemplates() {
		templates[role.Name] = role
	}
	member := templates["project-member"].Rules
	readonly := templates["read-only"].Rules
	clusterOwner := templates["cluster-owner"].Rules
	clusterAdmin := templates["cluster-admin"].Rules
	for _, resource := range []string{
		"monitoringqueries", "prometheusrules", "servicemonitors", "podmonitors",
		"alertmanagerconfigs", "alertmanagersilences", "loggingflows", "loggingoutputs",
		"events", "logs", "alerts",
	} {
		if !matchesRule(member, resource, "get") {
			t.Errorf("project-member 应可读取 %s", resource)
		}
		if !matchesRule(readonly, resource, "get") {
			t.Errorf("read-only 应可读取 %s", resource)
		}
	}
	for _, resource := range []string{"prometheusrules", "servicemonitors", "podmonitors", "alertmanagerconfigs", "alertmanagersilences", "loggingflows", "loggingoutputs", "logs"} {
		if !matchesRule(member, resource, "create") {
			t.Errorf("project-member 应可写入 %s", resource)
		}
		if matchesRule(readonly, resource, "create") {
			t.Errorf("read-only 不应写入 %s", resource)
		}
	}
	for _, resource := range []string{"monitoringstacks", "clusterloggingflows", "clusterloggingoutputs"} {
		if matchesRule(member, resource, "create") || matchesRule(member, resource, "update") {
			t.Errorf("project-member 不应管理集群级 %s", resource)
		}
		if !matchesRule(clusterOwner, resource, "update") || !matchesRule(clusterAdmin, resource, "update") {
			t.Errorf("cluster-owner/cluster-admin 应可管理 %s", resource)
		}
		if got := PermissionForRequest(http.MethodPost, "/api/observability/cluster-log-flows").Scope; got != ScopeCluster {
			t.Errorf("cluster-log-flows scope = %s", got)
		}
	}
}

func TestDisabledUsersAreDeniedAccess(t *testing.T) {
	if userStatusAllowsAccess("Disabled") {
		t.Fatal("Disabled user must not be allowed to access the API")
	}
	for _, status := range []string{"", "Active", "enabled"} {
		if !userStatusAllowsAccess(status) {
			t.Fatalf("status %q should be allowed", status)
		}
	}
}

func TestAllSelectedClustersClusterWideRejectsMixedScope(t *testing.T) {
	clusterWide := map[string]bool{"prod": true}
	if !allSelectedClustersClusterWide(map[string]bool{"prod": true}, clusterWide) {
		t.Fatal("single cluster with cluster-wide grant should allow all namespaces")
	}
	if allSelectedClustersClusterWide(map[string]bool{"prod": true, "staging": true}, clusterWide) {
		t.Fatal("mixed cluster-wide and Project scope must not globally allow all namespaces")
	}
}

func TestRuleMatching(t *testing.T) {
	rules := []Rule{
		{Resources: []string{"deployments", "pods"}, Verbs: []string{"get", "list", "create", "update"}},
		{Resources: []string{"secrets"}, ResourceNames: []string{"only-this"}, Verbs: []string{"get"}},
	}
	if !matchesRule(rules, "pods", "get") {
		t.Fatal("pods get 应匹配")
	}
	if !matchesRule(rules, "deployments", "watch") {
		t.Fatal("get/list 规则应允许 watch")
	}
	if matchesRule(rules, "secrets", "get") {
		t.Fatal("带 resourceNames 限制的规则不应在未校验名称时放行")
	}
	if matchesRule(rules, "nodes", "get") {
		t.Fatal("未声明的资源不应匹配")
	}
	if matchesRule(rules, "pods", "delete") {
		t.Fatal("未声明的动词不应匹配")
	}
}

func TestBuiltinRolesContainRancherCoreRoles(t *testing.T) {
	templates := map[string]RoleTemplate{}
	for _, role := range DefaultRoleTemplates() {
		templates[role.Name] = role
	}
	for _, name := range []string{"cluster-owner", "cluster-member", "project-owner", "project-member", "read-only", "cluster-admin"} {
		if _, ok := templates[name]; !ok {
			t.Errorf("缺少内置角色模板 %s", name)
		}
	}
	if templates["project-member"].Context != ContextProject {
		t.Fatalf("project-member context = %s", templates["project-member"].Context)
	}
	if templates["cluster-member"].Context != ContextCluster {
		t.Fatalf("cluster-member context = %s", templates["cluster-member"].Context)
	}
	global := map[string]GlobalRole{}
	for _, role := range DefaultGlobalRoles() {
		global[role.Name] = role
	}
	for _, name := range []string{"admin", "user", "users-manage", "roles-manage", "authn-manage", "settings-manage"} {
		if _, ok := global[name]; !ok {
			t.Errorf("缺少内置全局角色 %s", name)
		}
	}
	if len(global["admin"].Rules) == 0 || !matchesRule(global["admin"].Rules, "settings", "delete") {
		t.Fatal("admin 全局角色必须拥有全部资源权限")
	}
	for _, name := range []string{"user", "user-base"} {
		if !matchesRule(global[name].Rules, "catalog-repos", "get") {
			t.Errorf("global role %s should be able to read Helm catalogs", name)
		}
	}
	for _, retired := range []string{"developer", "viewer", "standard-user"} {
		if _, exists := global[retired]; exists {
			t.Errorf("已下线角色 %s 不应再作为内置全局角色", retired)
		}
		if !IsRetiredGlobalRole(retired) {
			t.Errorf("IsRetiredGlobalRole(%q) = false", retired)
		}
	}
	if !matchesRule(global["catalog-manage"].Rules, "catalog-repos", "create") {
		t.Fatal("catalog-manage should manage global catalog repositories")
	}
}

func TestOwnerRolesAllowGenericCustomResources(t *testing.T) {
	templates := map[string]RoleTemplate{}
	for _, role := range DefaultRoleTemplates() {
		templates[role.Name] = role
	}
	if !matchesRule(templates["cluster-owner"].Rules, "mycustomresources", "update") {
		t.Fatal("cluster-owner must be able to manage discovered custom resources")
	}
	if !matchesRule(templates["project-owner"].Rules, "mycustomresources", "update") {
		t.Fatal("project-owner must be able to manage project custom resources")
	}
}

func TestProjectMemberCanReadRancherClusterScopedStorageResources(t *testing.T) {
	templates := map[string]RoleTemplate{}
	for _, role := range DefaultRoleTemplates() {
		templates[role.Name] = role
	}
	member := templates["project-member"].Rules
	for _, resource := range []string{"persistentvolumes", "storageclasses", "limitranges", "resourcequotas"} {
		if !matchesRule(member, resource, "get") {
			t.Errorf("project-member 应可读取 %s", resource)
		}
	}
	if matchesRule(member, "persistentvolumes", "delete") {
		t.Fatal("project-member 不应删除集群级 PersistentVolume")
	}
}

func TestHelmOperationsFollowProjectPermissions(t *testing.T) {
	templates := map[string]RoleTemplate{}
	for _, role := range DefaultRoleTemplates() {
		templates[role.Name] = role
	}
	if !matchesRule(templates["project-member"].Rules, "helm-operations", "create") {
		t.Fatal("project-member should be able to create Helm operations")
	}
	if !matchesRule(templates["read-only"].Rules, "helm-operations", "get") {
		t.Fatal("read-only should be able to inspect Helm operations")
	}
	if matchesRule(templates["read-only"].Rules, "helm-operations", "create") {
		t.Fatal("read-only must not be able to create Helm operations")
	}
}

func TestFleetWorkspaceInheritedPermissions(t *testing.T) {
	roles := map[string]GlobalRole{}
	for _, role := range DefaultGlobalRoles() {
		roles[role.Name] = role
	}
	permissionFor := func(method, path string) permission {
		return PermissionForRequest(method, path)
	}

	decision := fleetWorkspaceDecision([]string{"fleetworkspace-member"}, roles, AuthorizeRequest{Workspace: "team-a"}, permissionFor("POST", "/api/fleet/git-repos"))
	if !decision.Allowed {
		t.Fatalf("fleetworkspace-member should create GitRepo in team-a: %+v", decision)
	}
	decision = fleetWorkspaceDecision([]string{"fleetworkspace-member"}, roles, AuthorizeRequest{Workspace: "team-a"}, permissionFor("DELETE", "/api/fleet/clusters/team-a/local"))
	if decision.Allowed {
		t.Fatalf("fleetworkspace-member must not delete Fleet Cluster: %+v", decision)
	}
	decision = fleetWorkspaceDecision([]string{"fleetworkspace-readonly"}, roles, AuthorizeRequest{Workspace: "team-a"}, permissionFor("POST", "/api/fleet/git-repos"))
	if decision.Allowed {
		t.Fatal("fleetworkspace-readonly must not create GitRepo")
	}
	decision = fleetWorkspaceDecision([]string{"fleetworkspace-readonly"}, roles, AuthorizeRequest{Workspace: "team-a"}, permissionFor("GET", "/api/fleet/bundles"))
	if !decision.Allowed {
		t.Fatalf("fleetworkspace-readonly should list Bundles: %+v", decision)
	}
	decision = fleetWorkspaceDecision([]string{"fleetworkspace-admin"}, roles, AuthorizeRequest{Workspace: "fleet-local"}, permissionFor("POST", "/api/fleet/git-repos"))
	if decision.Allowed {
		t.Fatal("non-admin fleetworkspace-admin must not modify reserved fleet-local workspace")
	}
	decision = fleetWorkspaceDecision([]string{"fleetworkspace-member"}, roles, AuthorizeRequest{}, permissionFor("GET", "/api/fleet/git-repos"))
	if decision.Allowed {
		t.Fatal("workspace scoped Fleet resource requires explicit workspace")
	}
	decision = fleetWorkspaceDecision([]string{"fleetworkspace-member"}, roles, AuthorizeRequest{}, permissionFor("GET", "/api/fleet/workspaces"))
	if !decision.Allowed || !decision.AllWorkspaces {
		t.Fatalf("fleetworkspace-member should list visible workspaces metadata: %+v", decision)
	}
	decision = fleetWorkspaceDecision([]string{"fleetworkspaces-manage"}, roles, AuthorizeRequest{}, permissionFor("POST", "/api/fleet/workspaces"))
	if !decision.Allowed {
		t.Fatalf("fleetworkspaces-manage should create workspaces: %+v", decision)
	}
	decision = fleetWorkspaceDecision([]string{"fleetworkspace-member"}, roles, AuthorizeRequest{}, permissionFor("POST", "/api/fleet/workspaces"))
	if decision.Allowed {
		t.Fatal("fleetworkspace-member must not create workspaces")
	}
}

func TestLegacyRolesRetiredReason(t *testing.T) {
	req := AuthorizeRequest{LegacyRoles: []string{"developer"}}
	reason := deniedReason(req, "默认拒绝")
	if !strings.Contains(reason, "已下线") || !strings.Contains(reason, "developer") {
		t.Fatalf("旧角色拒绝原因 = %q", reason)
	}
	if got := deniedReason(AuthorizeRequest{LegacyRoles: []string{"user"}}, "默认拒绝"); got != "默认拒绝" {
		t.Fatalf("新角色拒绝原因 = %q", got)
	}
}

func TestUnknownModuleDefaultsToDeny(t *testing.T) {
	if got := PermissionForRequest(http.MethodGet, "/api/unregistered-module/things"); got.Scope != ScopeUnknown {
		t.Fatalf("未登记模块的作用域 = %q，应为 %q", got.Scope, ScopeUnknown)
	}
	// 已登记的模块都必须有明确的作用域，不能落到默认拒绝。
	for module := range knownAPIModules {
		got := PermissionForRequest(http.MethodGet, "/api/"+module+"/sample")
		if got.Scope == ScopeUnknown || got.Scope == "" {
			t.Errorf("已登记模块 %s 的作用域为 %q", module, got.Scope)
		}
	}
	if got := PermissionForRequest(http.MethodGet, "/api/auth/providers"); got.Scope != ScopeGlobal {
		t.Fatalf("auth 模块作用域 = %q", got.Scope)
	}
	// 实际存在的全部 API 模块都要登记，防止已有接口被误拒。
	real := []string{
		"observability", "auth", "fleet", "cluster", "security", "workload", "k8s",
		"system", "config", "operation", "overview", "storage", "network", "ops", "delivery",
	}
	for _, module := range real {
		if !knownAPIModules[module] {
			t.Errorf("现有模块 %s 未登记", module)
		}
	}
}

func TestMonitoringReadAccessForClusterMemberAndMonitoringUIView(t *testing.T) {
	templates := map[string]RoleTemplate{}
	for _, role := range DefaultRoleTemplates() {
		templates[role.Name] = role
	}
	member, ok := templates["cluster-member"]
	if !ok {
		t.Fatal("缺少内置角色 cluster-member")
	}
	view, ok := templates["monitoring-ui-view"]
	if !ok {
		t.Fatal("缺少内置角色 monitoring-ui-view")
	}
	if view.Context != ContextCluster || !view.Builtin {
		t.Fatalf("monitoring-ui-view 应为内置的集群角色: %+v", view)
	}
	for _, resource := range monitoringReadResources {
		if !matchesRule(member.Rules, resource, "get") {
			t.Errorf("cluster-member 应可读取 %s", resource)
		}
		if !matchesRule(view.Rules, resource, "get") {
			t.Errorf("monitoring-ui-view 应可读取 %s", resource)
		}
	}
	// 只读：集群成员不能安装组件、写规则或创建静默。
	for _, resource := range []string{"monitoringstacks", "prometheusrules", "alertmanagerconfigs"} {
		if matchesRule(member.Rules, resource, "create") || matchesRule(member.Rules, resource, "update") || matchesRule(member.Rules, resource, "delete") {
			t.Errorf("cluster-member 不应写 %s", resource)
		}
	}
	if matchesRule(member.Rules, "alertmanagersilences", "create") {
		t.Error("cluster-member 不应创建静默")
	}
	for _, resource := range []string{"logs", "logginginstances"} {
		if !matchesRule(member.Rules, resource, "get") || !matchesRule(member.Rules, resource, "list") {
			t.Errorf("cluster-member 应可读取 %s", resource)
		}
		if matchesRule(member.Rules, resource, "create") || matchesRule(member.Rules, resource, "update") || matchesRule(member.Rules, resource, "delete") {
			t.Errorf("cluster-member 不应写 %s", resource)
		}
	}
}

func TestProvisioningPermissionMapping(t *testing.T) {
	cases := []struct {
		method, path, resource, verb, scope string
	}{
		{"POST", "/api/provisioning/clusters", "clusters", "create", ScopeGlobal},
		{"POST", "/api/provisioning/clusters/fromTemplate", "clusters", "create", ScopeGlobal},
		{"POST", "/api/provisioning/clusters/importYaml", "clusters", "create", ScopeGlobal},
		{"GET", "/api/provisioning/clusters", "clusters", "list", ScopeCluster},
		{"POST", "/api/provisioning/clusters/1/pause", "clusters", "update", ScopeCluster},
		{"POST", "/api/provisioning/clusters/1/refresh", "clusters", "update", ScopeCluster},
		{"GET", "/api/provisioning/clusters/1/logs", "clusters", "get", ScopeCluster},
		{"GET", "/api/provisioning/kdm/versions", "kdm", "get", ScopeSelf},
		{"POST", "/api/provisioning/kdm/refresh", "settings", "update", ScopeGlobal},
		{"POST", "/api/provisioning/cloud-credentials", "cloudcredentials", "create", ScopeGlobal},
		{"GET", "/api/provisioning/node-drivers", "nodedrivers", "list", ScopeGlobal},
		{"GET", "/api/provisioning/kontainer-drivers", "kontainerdrivers", "list", ScopeGlobal},
		{"POST", "/api/provisioning/kontainer-drivers", "kontainerdrivers", "create", ScopeGlobal},
		{"POST", "/api/provisioning/kontainer-drivers/1/deactivate", "kontainerdrivers", "update", ScopeGlobal},
		{"POST", "/api/provisioning/kontainer-drivers/1/delete", "kontainerdrivers", "delete", ScopeGlobal},
		{"POST", "/api/provisioning/machine-configs/amazonec2", "machineconfigs", "create", ScopeGlobal},
		{"GET", "/api/provisioning/machines", "machines", "list", ScopeCluster},
		{"POST", "/api/provisioning/cluster-template-revisions/1/listquestions", "clustertemplaterevisions", "update", ScopeGlobal},
	}
	for _, tc := range cases {
		got := PermissionForRequest(tc.method, tc.path)
		if got.Resource != tc.resource || got.Verb != tc.verb || got.Scope != tc.scope {
			t.Errorf("%s %s = %+v, want %s/%s/%s", tc.method, tc.path, got, tc.resource, tc.verb, tc.scope)
		}
	}
	var clustersCreate *GlobalRole
	for _, role := range DefaultGlobalRoles() {
		if role.Name == "clusters-create" {
			copy := role
			clustersCreate = &copy
			break
		}
	}
	if clustersCreate == nil {
		t.Fatal("缺少 clusters-create 内置角色")
	}
	if !matchesRule(clustersCreate.Rules, "kontainerdrivers", "list") {
		t.Error("clusters-create 应可读取 kontainerdrivers")
	}
	if matchesRule(clustersCreate.Rules, "kontainerdrivers", "create") {
		t.Error("clusters-create 不应可写 kontainerdrivers")
	}
}
