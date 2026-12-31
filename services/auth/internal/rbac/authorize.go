package rbac

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
)

// Authorize evaluates a Kcloude request against Rancher style global,
// cluster, and project role bindings.
func Authorize(ctx context.Context, conn *sql.DB, req AuthorizeRequest) (decision Decision, err error) {
	perm := PermissionForRequest(req.Method, req.Path)
	decision = Decision{}
	defer func() {
		if len(decision.Groups) == 0 {
			// Subjects are cached by this function's caller; derive groups lazily
			// only for accepted decisions to avoid extra DB work on denials.
			if decision.Allowed {
				if subjects, err := subjectSet(ctx, conn, req.Actor); err == nil {
					decision.Groups = groupPrincipals(subjects)
				}
			}
		}
	}()
	if perm.IsEmpty() {
		decision.Reason = "无法识别的 API 权限"
		return decision, nil
	}
	if IsGuestActor(req.Actor) {
		if perm.Scope == ScopeSelf {
			if !guestSelfRequestAllowed(req.Method, req.Path) {
				decision.Reason = "游客账号不能修改个人账号设置"
				return decision, nil
			}
		} else if !guestVerbAllowed(perm.Verb) {
			decision.Reason = "游客账号只允许查看和添加，不能修改或删除"
			return decision, nil
		}
	}
	if IsSystemAccount(req.Actor) {
		if allowed, reason := systemAccountActionAllowed(req.Path, perm); !allowed {
			decision.Reason = reason
			return decision, nil
		}
	}
	if status, found, err := userStatus(ctx, conn, req.Actor); err != nil {
		return decision, err
	} else if found && !userStatusAllowsAccess(status) {
		decision.Reason = "用户已被禁用"
		return decision, nil
	}
	if perm.Scope == ScopeSelf {
		decision.Allowed = true
		decision.AllClusters = true
		decision.AllNamespaces = true
		return decision, nil
	}

	admin := containsFold(req.LegacyRoles, "platform-admin") || containsFold(req.LegacyRoles, "admin")
	subjects, err := subjectSet(ctx, conn, req.Actor)
	if err != nil {
		return decision, err
	}
	globalBindings, err := loadGlobalBindings(ctx, conn, subjects)
	if err != nil {
		return decision, err
	}
	clusterBindings, err := loadClusterBindings(ctx, conn, subjects)
	if err != nil {
		return decision, err
	}
	projectBindings, err := loadProjectBindings(ctx, conn, subjects)
	if err != nil {
		return decision, err
	}

	for _, b := range globalBindings {
		if strings.EqualFold(b.GlobalRoleName, "admin") {
			admin = true
			break
		}
	}
	if admin {
		decision.Allowed = true
		decision.Admin = true
		decision.AllClusters = true
		decision.AllNamespaces = true
		return decision, nil
	}
	// 未登记授权映射的模块默认拒绝，避免新增接口因默认作用域被意外放行。
	if perm.Scope == ScopeUnknown {
		decision.Reason = "接口未登记授权映射，默认拒绝"
		return decision, nil
	}
	if perm.Scope == ScopeFleetWorkspace {
		return authorizeFleetWorkspace(ctx, conn, req, perm, globalBindings)
	}

	clusters := map[string]bool{}
	clusterWide := map[string]bool{}
	namespacesByCluster := map[string]map[string]bool{}
	allNamespaces := false
	globalMatched := false
	projectMatched := false

	addClusterWide := func(cluster string) {
		if cluster == "" {
			return
		}
		clusters[cluster] = true
		clusterWide[cluster] = true
	}
	addNamespace := func(cluster, ns string) {
		if cluster == "" || ns == "" {
			return
		}
		clusters[cluster] = true
		if namespacesByCluster[cluster] == nil {
			namespacesByCluster[cluster] = map[string]bool{}
		}
		namespacesByCluster[cluster][ns] = true
	}

	// Global roles apply to all clusters/namespaces for namespace-level and
	// cluster-level resources, matching Rancher's global namespace access.
	for _, b := range globalBindings {
		rules, err := collectRules(ctx, conn, b.GlobalRoleName, ContextGlobal, map[string]bool{})
		if err != nil {
			if isNoRows(err) {
				continue
			}
			return decision, err
		}
		if matchesRule(rules, perm.Resource, perm.Verb) {
			globalMatched = true
			break
		}
	}
	if globalMatched {
		decision.Allowed = true
		decision.AllClusters = true
		decision.AllNamespaces = true
		return decision, nil
	}

	// GlobalRole.inheritedClusterRoles grants the inherited cluster role in
	// every cluster. This is how Rancher grants cluster-wide access without
	// per-cluster ClusterRoleTemplateBindings.
	if perm.Scope == ScopeCluster || perm.Scope == ScopeProject {
		inheritedNames := make([]string, 0)
		for _, b := range globalBindings {
			role, err := loadGlobalRole(ctx, conn, b.GlobalRoleName)
			if err != nil {
				if isNoRows(err) {
					continue
				}
				return decision, err
			}
			inheritedNames = append(inheritedNames, role.InheritedClusterRoles...)
		}
		inheritedRules, err := collectInheritedClusterRules(inheritedNames, func(name string) ([]Rule, error) {
			return collectRules(ctx, conn, name, ContextCluster, map[string]bool{})
		})
		if err != nil {
			return decision, err
		}
		if len(inheritedRules) > 0 && matchesRule(inheritedRules, perm.Resource, perm.Verb) {
			decision.Allowed = true
			decision.AllClusters = true
			decision.AllNamespaces = true
			return decision, nil
		}
	}

	// ClusterRoleTemplateBindings grant cluster-wide access to the bound cluster.
	for _, b := range clusterBindings {
		if req.Cluster != "" && b.ClusterName != req.Cluster {
			continue
		}
		rules, err := collectRules(ctx, conn, b.RoleTemplateName, ContextCluster, map[string]bool{})
		if err != nil {
			if isNoRows(err) {
				continue
			}
			return decision, err
		}
		if perm.SelfKubeconfig || matchesRule(rules, perm.Resource, perm.Verb) {
			addClusterWide(b.ClusterName)
		}
	}

	// ProjectRoleTemplateBindings are scoped to namespaces in that project.
	for _, b := range projectBindings {
		if req.ProjectID != 0 && b.ProjectID != req.ProjectID {
			continue
		}
		project, err := loadDataByID(conn, tableProjects, b.ProjectID)
		if err != nil {
			if isNoRows(err) {
				continue
			}
			return decision, err
		}
		projectCluster := text(project["cluster"])
		if projectCluster == "" {
			projectCluster = b.ClusterName
		}
		if req.Cluster != "" && projectCluster != req.Cluster {
			continue
		}
		rules, err := collectRules(ctx, conn, b.RoleTemplateName, ContextProject, map[string]bool{})
		if err != nil {
			if isNoRows(err) {
				continue
			}
			return decision, err
		}
		if !perm.SelfKubeconfig && !matchesRule(rules, perm.Resource, perm.Verb) {
			continue
		}
		projectMatched = true
		if projectCluster != "" {
			clusters[projectCluster] = true
		}
		nsList, err := projectNamespaceNames(ctx, conn, b.ProjectID)
		if err != nil {
			return decision, err
		}
		if req.Namespace != "" {
			if req.ProjectID == b.ProjectID && perm.Verb == "create" && perm.Resource == "namespaces" {
				addNamespace(projectCluster, req.Namespace)
				continue
			}
			for _, ns := range nsList {
				if ns == req.Namespace {
					addNamespace(projectCluster, ns)
				}
			}
			continue
		}
		for _, ns := range nsList {
			addNamespace(projectCluster, ns)
		}
	}

	if perm.Scope == ScopeGlobal && globalMatched {
		decision.Allowed = true
		decision.AllClusters = true
		decision.AllNamespaces = true
		return decision, nil
	}

	// Cluster-scoped request with a concrete cluster.
	if perm.Scope == ScopeCluster || perm.Scope == ScopeProject {
		selectedClusters := map[string]bool{}
		hasClusterWideGrant := false
		for cluster := range clusterWide {
			if req.Cluster == "" || cluster == req.Cluster {
				hasClusterWideGrant = true
				break
			}
		}
		if req.Cluster != "" {
			if clusterWide[req.Cluster] {
				selectedClusters[req.Cluster] = true
				allNamespaces = true
			} else if nsSet := namespacesByCluster[req.Cluster]; len(nsSet) > 0 || projectMatched {
				if perm.Scope == ScopeProject || projectMatched {
					selectedClusters[req.Cluster] = true
				}
			}
		} else {
			for c := range clusterWide {
				selectedClusters[c] = true
			}
			for c := range clusters {
				selectedClusters[c] = true
			}
			if hasClusterWideGrant {
				if allSelectedClustersClusterWide(selectedClusters, clusterWide) {
					allNamespaces = true
				}
			}
		}

		if len(selectedClusters) == 0 {
			decision.Reason = deniedReason(req, "当前角色无权访问目标资源或集群/项目范围")
			return decision, nil
		}
		if req.ProjectID == 0 && !hasClusterWideGrant && !globalMatched {
			switch perm.Resource {
			case "projectroletemplatebindings", "resourcequotas":
				decision.Reason = "Project 角色访问该资源需要指定 projectId"
				return decision, nil
			}
		}

		decision.Allowed = true
		decision.Clusters = sortedKeys(selectedClusters)
		if perm.Scope == ScopeCluster && req.Cluster != "" && !allNamespaces && !clusterWide[req.Cluster] && !perm.SelfKubeconfig {
			// Project roles cannot grant cluster-level resources.
			if perm.Resource != "projects" && perm.Resource != "namespaces" && perm.Resource != "resourcequotas" {
				decision.Allowed = false
				decision.Reason = "Project 角色无权访问集群级资源"
				return decision, nil
			}
		}
		if allNamespaces || (req.Cluster != "" && clusterWide[req.Cluster]) {
			decision.AllNamespaces = true
			return decision, nil
		}
		// Project scope: namespace list is restricted.
		if req.Cluster != "" {
			nsSet := namespacesByCluster[req.Cluster]
			if req.Namespace != "" {
				if !nsSet[req.Namespace] {
					decision.Allowed = false
					decision.Reason = "当前账号无权访问命名空间 " + req.Namespace
					return decision, nil
				}
				decision.Namespaces = []string{req.Namespace}
				return decision, nil
			}
			if perm.Scope != ScopeProject && !perm.SelfKubeconfig {
				decision.Allowed = false
				decision.Reason = "Project 角色只能访问 Project 内资源"
				return decision, nil
			}
			decision.Namespaces = sortedKeys(nsSet)
			if len(decision.Namespaces) == 0 && !(projectMatched && req.ProjectID != 0) && !perm.SelfKubeconfig {
				decision.Allowed = false
				decision.Reason = "Project 尚未绑定任何命名空间"
				return decision, nil
			}
			return decision, nil
		}
		// No concrete cluster: merge namespaces across clusters.
		nsSet := map[string]bool{}
		for _, set := range namespacesByCluster {
			for ns := range set {
				nsSet[ns] = true
			}
		}
		decision.Namespaces = sortedKeys(nsSet)
		if len(decision.Namespaces) == 0 && !decision.AllNamespaces {
			decision.Allowed = false
			decision.Reason = "当前角色只能访问 Project 内资源"
			return decision, nil
		}
		return decision, nil
	}

	decision.Reason = deniedReason(req, "当前角色无权执行该操作")
	return decision, nil
}

func authorizeFleetWorkspace(ctx context.Context, conn *sql.DB, req AuthorizeRequest, perm permission, bindings []GlobalRoleBinding) (Decision, error) {
	roleNames := make([]string, 0, len(bindings))
	roles := map[string]GlobalRole{}
	for _, binding := range bindings {
		roleNames = append(roleNames, binding.GlobalRoleName)
		if _, loaded := roles[binding.GlobalRoleName]; loaded {
			continue
		}
		role, err := loadGlobalRole(ctx, conn, binding.GlobalRoleName)
		if err != nil {
			if isNoRows(err) {
				continue
			}
			return Decision{}, err
		}
		roles[binding.GlobalRoleName] = *role
	}
	return fleetWorkspaceDecision(roleNames, roles, req, perm), nil
}

func fleetWorkspaceDecision(roleNames []string, roles map[string]GlobalRole, req AuthorizeRequest, perm permission) Decision {
	if req.Workspace == "fleet-local" {
		return Decision{Reason: "fleet-local 是 Fleet 保留 Workspace，仅管理员可访问"}
	}
	for _, roleName := range roleNames {
		if strings.EqualFold(roleName, "admin") {
			return Decision{Allowed: true, Admin: true, AllNamespaces: true, AllWorkspaces: true}
		}
	}
	if perm.Resource == "fleet-workspaces" {
		globalAllowed := false
		for _, roleName := range roleNames {
			role, ok := roles[roleName]
			if !ok {
				continue
			}
			if matchesRule(role.Rules, perm.Resource, perm.Verb) {
				globalAllowed = true
				break
			}
			if role.InheritedFleetWorkspacePermissions != nil &&
				fleetVerbAllowed(role.InheritedFleetWorkspacePermissions.WorkspaceVerbs, perm.Verb) {
				if req.Workspace == "" {
					return Decision{Allowed: true, AllWorkspaces: true, AllNamespaces: true}
				}
				return Decision{Allowed: true, Workspaces: []string{req.Workspace}, AllNamespaces: true}
			}
		}
		if globalAllowed {
			decision := Decision{Allowed: true, AllNamespaces: true}
			if req.Workspace == "" {
				decision.AllWorkspaces = true
			} else {
				decision.Workspaces = []string{req.Workspace}
			}
			return decision
		}
		return Decision{Reason: "当前账号无权访问 Fleet Workspace"}
	}
	apiResource := fleetAPIResource(perm.Resource)
	if apiResource == "" {
		return Decision{Reason: "未知 Fleet 资源"}
	}
	if strings.TrimSpace(req.Workspace) == "" {
		return Decision{Reason: "访问 Fleet 资源需要指定 workspace 参数"}
	}
	for _, roleName := range roleNames {
		role, ok := roles[roleName]
		if !ok || role.InheritedFleetWorkspacePermissions == nil {
			continue
		}
		if matchesRule(role.InheritedFleetWorkspacePermissions.ResourceRules, apiResource, perm.Verb) {
			return Decision{
				Allowed:       true,
				AllNamespaces: true,
				Workspaces:    []string{req.Workspace},
			}
		}
	}
	return Decision{Reason: "当前账号无权访问 Workspace " + req.Workspace + " 的 Fleet 资源"}
}

func fleetAPIResource(resource string) string {
	switch resource {
	case "fleet-gitrepos":
		return "gitrepos"
	case "fleet-bundles":
		return "bundles"
	case "fleet-bundle-deployments":
		return "bundledeployments"
	case "fleet-cluster-groups":
		return "clustergroups"
	case "fleet-clusters":
		return "clusters"
	default:
		return ""
	}
}

func fleetVerbAllowed(verbs []string, verb string) bool {
	if permissionInResources(verb, verbs) {
		return true
	}
	if (verb == "get" || verb == "list") && permissionInResources("watch", verbs) {
		return true
	}
	return verb == "watch" && (permissionInResources("get", verbs) || permissionInResources("list", verbs))
}

func allSelectedClustersClusterWide(selectedClusters, clusterWide map[string]bool) bool {
	if len(selectedClusters) == 0 {
		return false
	}
	for cluster := range selectedClusters {
		if !clusterWide[cluster] {
			return false
		}
	}
	return true
}

func userStatus(ctx context.Context, conn *sql.DB, username string) (status string, found bool, err error) {
	username = strings.TrimSpace(username)
	if username == "" || conn == nil {
		return "", false, nil
	}
	var raw []byte
	err = conn.QueryRowContext(ctx,
		"SELECT data FROM `security_users` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = ? ORDER BY id LIMIT 1",
		username,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", false, err
	}
	if status, ok := data["status"].(string); ok {
		return strings.TrimSpace(status), true, nil
	}
	return "Active", true, nil
}

func userStatusAllowsAccess(status string) bool {
	status = strings.ToLower(strings.TrimSpace(status))
	return status == "" || status == "active" || status == "enabled"
}

func permissionInResources(resource string, list []string) bool {
	for _, item := range list {
		if item == "*" || strings.EqualFold(item, resource) {
			return true
		}
	}
	return false
}

func matchesRule(rules []Rule, resource, verb string) bool {
	for _, rule := range rules {
		if len(rule.ResourceNames) > 0 {
			continue
		}
		if !permissionInResources(resource, rule.Resources) {
			continue
		}
		if permissionInResources(verb, rule.Verbs) {
			return true
		}
		if (verb == "get" || verb == "list") && permissionInResources("watch", rule.Verbs) {
			return true
		}
		if verb == "watch" && (permissionInResources("get", rule.Verbs) || permissionInResources("list", rule.Verbs)) {
			return true
		}
	}
	return false
}

// RetiredGlobalRoles 是已下线的历史全局角色，绑定不再生效。
var RetiredGlobalRoles = []string{"developer", "viewer", "standard-user"}

// IsRetiredGlobalRole 判断角色名是否属于已下线的历史角色。
func IsRetiredGlobalRole(name string) bool {
	return containsFold(RetiredGlobalRoles, name)
}

func deniedReason(req AuthorizeRequest, fallback string) string {
	retired := make([]string, 0)
	for _, role := range req.LegacyRoles {
		if IsRetiredGlobalRole(role) {
			retired = append(retired, strings.TrimSpace(role))
		}
	}
	if len(retired) > 0 {
		return "角色 " + strings.Join(retired, ", ") + " 已下线，请联系管理员改绑新角色"
	}
	return fallback
}

func projectNamespaceNames(ctx context.Context, conn *sql.DB, projectID uint64) ([]string, error) {
	rows, err := queryDataRows(ctx, conn, tableProjectNamespaces, "")
	if err != nil {
		if isMissingTable(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]string, 0)
	for _, row := range rows {
		if uint64Value(row["projectId"]) != projectID {
			continue
		}
		if ns := text(row["namespace"]); ns != "" {
			out = append(out, ns)
		}
	}
	sort.Strings(out)
	return out, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func containsFold(list []string, value string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), strings.TrimSpace(value)) {
			return true
		}
	}
	return false
}

func hasGlobalRole(bindings []GlobalRoleBinding, role string) bool {
	for _, b := range bindings {
		if strings.EqualFold(b.GlobalRoleName, role) {
			return true
		}
	}
	return false
}

func groupPrincipals(subjects map[string]bool) []string {
	out := make([]string, 0)
	for subject := range subjects {
		if strings.HasPrefix(subject, "group:") {
			out = append(out, strings.TrimPrefix(subject, "group:"))
		}
	}
	sort.Strings(out)
	return out
}

func collectInheritedClusterRules(names []string, collect func(string) ([]Rule, error)) ([]Rule, error) {
	rules := make([]Rule, 0)
	for _, name := range names {
		sub, err := collect(name)
		if err != nil {
			if isNoRows(err) {
				continue
			}
			return nil, err
		}
		rules = append(rules, sub...)
	}
	return rules, nil
}
