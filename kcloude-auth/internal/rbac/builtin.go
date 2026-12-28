package rbac

var (
	readVerbs  = []string{"get", "list", "watch"}
	writeVerbs = []string{"get", "list", "watch", "create", "update", "patch", "delete", "deletecollection", "use"}
	allVerbs   = []string{"*"}
)

var projectResources = []string{
	"deployments", "replicasets", "pods", "statefulsets", "daemonsets", "jobs", "cronjobs",
	"helmapps", "helm-operations", "services", "ingresses", "networkpolicies", "persistentvolumeclaims", "volumesnapshots",
	"configmaps", "secrets", "horizontalpodautoscalers", "serviceaccounts", "certificates",
	"registrycredentials", "basicauths", "sshauths", "poddisruptionbudgets", "limitranges",
	"endpoints", "events", "k8sresources", "releases", "prometheusrules", "alerts", "logs",
	"monitoringqueries", "servicemonitors", "podmonitors", "alertmanagerconfigs", "alertmanagersilences",
	"loggingflows", "loggingoutputs",
	"projectresources", "backups", "costrows", "invoices", "tickets", "projectroletemplatebindings",
	"namespaces", "resourcequotas", "projects", "workloadyaml", "ingresscontrollers",
}

// monitoringReadResources 是监控相关的只读资源：组件状态、指标查询、告警与静默、监控 CR。
// cluster-member 与 monitoring-ui-view 都按此范围授予读权限，对应 chart 自带的 monitoring-view 聚合角色。
var monitoringReadResources = []string{
	"monitoringstacks", "monitoringqueries", "alerts", "alertmanagersilences", "events",
	"prometheusrules", "servicemonitors", "podmonitors", "alertmanagerconfigs",
}

var clusterResources = []string{
	"clusters", "nodes", "clusterops", "projects", "namespaces", "resourcequotas",
	"clusterroletemplatebindings", "projectroletemplatebindings", "persistentvolumes",
	"storageclasses", "snapshotclasses", "ingressclasses",
	"clusterscans", "scanprofiles", "scanbenchmarks", "scanreports", "certificates",
}

var businessResources = append(append([]string{}, projectResources...), clusterResources...)

var globalManagementResources = []string{
	"users", "roles", "roletemplates", "globalroles", "globalrolebindings",
	"tenants", "authconfigs", "principals", "groups", "groupmembers",
	"settings", "features", "tokens", "license", "notifications", "auditlogs",
	"operations", "overview", "profile", "authsettings", "catalog-repos",
}

func ruleFor(resources []string, verbs []string) Rule {
	return Rule{
		APIGroups: []string{"*"},
		Resources: append([]string{}, resources...),
		Verbs:     append([]string{}, verbs...),
	}
}

func ruleForGroup(apiGroup string, resources []string, verbs []string) Rule {
	return Rule{
		APIGroups: []string{apiGroup},
		Resources: append([]string{}, resources...),
		Verbs:     append([]string{}, verbs...),
	}
}

func DefaultGlobalRoles() []GlobalRole {
	return []GlobalRole{
		{
			Name:        "admin",
			DisplayName: "Administrator",
			Description: "Rancher 等价全局管理员，拥有平台全部权限",
			Rules:       []Rule{ruleFor([]string{"*"}, allVerbs)},
			Builtin:     true,
		},
		{
			Name:        "developer",
			DisplayName: "Developer",
			Description: "兼容 Kcloude 原 developer 角色：可读写业务资源，仅作用于可访问集群",
			Rules: []Rule{
				ruleFor(businessResources, writeVerbs),
				ruleFor([]string{"catalog-repos"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "viewer",
			DisplayName: "Viewer",
			Description: "兼容 Kcloude 原 viewer 角色：业务资源只读，仅作用于可访问集群",
			Rules: []Rule{
				ruleFor(businessResources, readVerbs),
				ruleFor([]string{"catalog-repos"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "standard-user",
			DisplayName: "Standard User",
			Description: "可登录平台并读取基础设置，实际集群/项目权限由集群和项目角色绑定决定",
			Rules: []Rule{
				ruleFor([]string{"overview", "profile", "authsettings"}, readVerbs),
				ruleFor([]string{"settings", "catalog-repos"}, readVerbs),
				ruleFor([]string{"projects", "clusters"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "user",
			DisplayName: "User",
			Description: "Rancher 基础用户角色",
			Rules: []Rule{
				ruleFor([]string{"overview", "profile", "authsettings"}, readVerbs),
				ruleFor([]string{"settings", "catalog-repos"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "users-manage",
			DisplayName: "Manage Users",
			Description: "管理用户、用户组和 GlobalRoleBinding",
			Rules: []Rule{
				ruleFor([]string{"users", "globalrolebindings", "groups", "groupmembers", "principals", "globalroles"}, readVerbs),
				ruleFor([]string{"users", "globalrolebindings", "groups", "groupmembers"}, allVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "roles-manage",
			DisplayName: "Manage Roles",
			Description: "管理 RoleTemplate、GlobalRole 与绑定关系",
			Rules: []Rule{
				ruleFor([]string{"roletemplates", "globalroles", "globalrolebindings", "clusterroletemplatebindings", "projectroletemplatebindings"}, allVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "authn-manage",
			DisplayName: "Manage Authentication",
			Description: "管理认证 Provider 配置",
			Rules: []Rule{
				ruleFor([]string{"authconfigs", "authsettings", "principals"}, readVerbs),
				ruleFor([]string{"authconfigs"}, allVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "settings-manage",
			DisplayName: "Manage Settings",
			Description: "管理全局设置和 Feature Flag",
			Rules: []Rule{
				ruleFor([]string{"settings", "features", "psatemplates"}, allVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "backups-manage",
			DisplayName: "Manage Backups",
			Description: "管理平台备份、恢复与 ResourceSet",
			Rules:       []Rule{ruleFor([]string{"resourcesets", "platformbackups", "platformrestores"}, allVerbs)},
			Builtin:     true,
		},
		{
			Name:        "catalog-manage",
			DisplayName: "Manage Catalogs",
			Description: "管理全局 Helm Catalog 仓库与刷新缓存",
			Rules:       []Rule{ruleFor([]string{"catalog-repos"}, allVerbs)},
			Builtin:     true,
		},
		{
			Name:        "fleetworkspaces-manage",
			DisplayName: "Manage Fleet Workspaces",
			Description: "创建和删除 Fleet Workspace，管理 Fleet 管理配置",
			Rules: []Rule{
				ruleFor([]string{"fleet-workspaces", "fleet-settings"}, allVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "fleetworkspace-admin",
			DisplayName: "Fleet Workspace Admin",
			Description: "管理非 fleet-local Workspace 中的 Fleet 资源与 RoleBinding",
			InheritedFleetWorkspacePermissions: &FleetWorkspacePermission{
				ResourceRules: []Rule{
					ruleForGroup("fleet.cattle.io", []string{
						"clusterregistrationtokens", "gitreporestrictions", "clusterregistrations",
						"clusters", "gitrepos", "bundles", "clustergroups", "bundledeployments",
					}, allVerbs),
					ruleForGroup("rbac.authorization.k8s.io", []string{"rolebindings"}, allVerbs),
				},
				WorkspaceVerbs: append([]string{}, readVerbs...),
			},
			Builtin: true,
		},
		{
			Name:        "fleetworkspace-member",
			DisplayName: "Fleet Workspace Member",
			Description: "在非 fleet-local Workspace 中管理 GitRepo/Bundle，并读取其他 Fleet 资源",
			InheritedFleetWorkspacePermissions: &FleetWorkspacePermission{
				ResourceRules: []Rule{
					ruleForGroup("fleet.cattle.io", []string{"gitrepos", "bundles"}, allVerbs),
					ruleForGroup("fleet.cattle.io", []string{
						"clusterregistrationtokens", "gitreporestrictions", "clusterregistrations",
						"clusters", "clustergroups", "bundledeployments",
					}, readVerbs),
				},
				WorkspaceVerbs: append([]string{}, readVerbs...),
			},
			Builtin: true,
		},
		{
			Name:        "fleetworkspace-readonly",
			DisplayName: "Fleet Workspace Read-only",
			Description: "只读访问非 fleet-local Workspace 中的 Fleet 资源",
			InheritedFleetWorkspacePermissions: &FleetWorkspacePermission{
				ResourceRules: []Rule{
					ruleForGroup("fleet.cattle.io", []string{
						"clusterregistrationtokens", "gitreporestrictions", "clusterregistrations",
						"clusters", "gitrepos", "bundles", "clustergroups", "bundledeployments",
					}, readVerbs),
				},
				WorkspaceVerbs: append([]string{}, readVerbs...),
			},
			Builtin: true,
		},
	}
}

func DefaultRoleTemplates() []RoleTemplate {
	return []RoleTemplate{
		{
			Name:        "cluster-owner",
			DisplayName: "Cluster Owner",
			Context:     ContextCluster,
			Description: "集群所有者，可管理集群内全部资源和项目",
			Rules:       []Rule{ruleFor([]string{"*"}, allVerbs)},
			Builtin:     true,
			Locked:      true,
		},
		{
			Name:        "cluster-member",
			DisplayName: "Cluster Member",
			Context:     ContextCluster,
			Description: "集群成员，可查看集群信息、监控告警与日志，并创建项目",
			Rules: []Rule{
				ruleFor([]string{"clusters", "nodes", "clusterops", "projects", "namespaces", "resourcequotas", "clusterroletemplatebindings", "storageclasses", "ingressclasses", "persistentvolumes", "clusterscans", "scanprofiles", "scanbenchmarks", "scanreports", "certificates"}, readVerbs),
				ruleFor([]string{"projects"}, []string{"create"}),
				// 下游已映射为 Kubernetes view（含 chart 的 monitoring-view 聚合角色），
				// 平台层对监控资源同样给只读，写操作仍只有集群所有者可以执行。
				ruleFor(monitoringReadResources, readVerbs),
				// 集群成员可查看日志中心与 Logging 组件状态，写操作仍只有集群所有者可以执行。
				ruleFor([]string{"logs", "logginginstances"}, readVerbs),
			},
			Builtin: true,
			Locked:  true,
		},
		{
			Name:        "cluster-admin",
			DisplayName: "Kubernetes cluster-admin",
			Context:     ContextCluster,
			Description: "Kubernetes cluster-admin 等价的集群角色",
			Rules:       []Rule{ruleFor([]string{"*"}, allVerbs)},
			Builtin:     true,
			Locked:      true,
		},
		{
			Name:        "monitoring-ui-view",
			DisplayName: "View Monitoring",
			Context:     ContextCluster,
			Description: "查看监控组件状态、指标、告警与 Grafana（对应 Rancher 的 View Monitoring 角色）",
			Rules:       []Rule{ruleFor(monitoringReadResources, readVerbs)},
			Builtin:     true,
		},
		{
			Name:        "nodes-manage",
			DisplayName: "Manage Nodes",
			Context:     ContextCluster,
			Rules: []Rule{
				ruleFor([]string{"nodes", "clusterops"}, allVerbs),
				ruleFor([]string{"clusters"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "nodes-view",
			DisplayName: "View Nodes",
			Context:     ContextCluster,
			Rules: []Rule{
				ruleFor([]string{"nodes", "clusters"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "projects-create",
			DisplayName: "Create Projects",
			Context:     ContextCluster,
			Rules: []Rule{
				ruleFor([]string{"projects", "namespaces", "resourcequotas"}, writeVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "projects-view",
			DisplayName: "View All Projects",
			Context:     ContextCluster,
			Rules: []Rule{
				ruleFor([]string{"projects", "namespaces", "resourcequotas"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "clusterroletemplatebindings-manage",
			DisplayName: "Manage Cluster Members",
			Context:     ContextCluster,
			Rules: []Rule{
				ruleFor([]string{"clusterroletemplatebindings", "projectroletemplatebindings"}, allVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "clusterroletemplatebindings-view",
			DisplayName: "View Cluster Members",
			Context:     ContextCluster,
			Rules: []Rule{
				ruleFor([]string{"clusterroletemplatebindings", "projectroletemplatebindings"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "storage-manage",
			DisplayName: "Manage Storage",
			Context:     ContextCluster,
			Rules: []Rule{
				ruleFor([]string{"persistentvolumeclaims", "persistentvolumes", "storageclasses", "volumesnapshots", "snapshotclasses"}, allVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "project-owner",
			DisplayName: "Project Owner",
			Context:     ContextProject,
			Description: "项目所有者，可管理项目内资源、成员、命名空间和配额",
			Rules:       []Rule{ruleFor([]string{"*"}, allVerbs)},
			Builtin:     true,
			Locked:      true,
		},
		{
			Name:        "project-member",
			DisplayName: "Project Member",
			Context:     ContextProject,
			Description: "项目成员，可读写项目内 Kubernetes 资源",
			Rules: []Rule{
				ruleFor([]string{
					"deployments", "replicasets", "pods", "statefulsets", "daemonsets", "jobs", "cronjobs",
					"helmapps", "helm-operations", "services", "ingresses", "networkpolicies", "persistentvolumeclaims", "volumesnapshots",
					"configmaps", "secrets", "horizontalpodautoscalers", "serviceaccounts", "certificates",
					"registrycredentials", "basicauths", "sshauths", "projectresources", "poddisruptionbudgets",
					"limitranges", "endpoints", "events", "releases", "prometheusrules", "alerts", "logs",
					"monitoringqueries", "servicemonitors", "podmonitors", "alertmanagerconfigs", "alertmanagersilences",
					"loggingflows", "loggingoutputs",
					"backups", "costrows", "invoices", "tickets", "workloadyaml", "ingresscontrollers",
				}, writeVerbs),
				ruleFor([]string{"projects", "namespaces", "resourcequotas", "projectroletemplatebindings", "persistentvolumes", "storageclasses"}, readVerbs),
			},
			Builtin: true,
			Locked:  true,
		},
		{
			Name:        "read-only",
			DisplayName: "Read-only",
			Context:     ContextProject,
			Description: "项目只读角色",
			Rules: []Rule{
				ruleFor(projectResources, readVerbs),
				ruleFor([]string{"persistentvolumes", "storageclasses"}, readVerbs),
			},
			Builtin: true,
			Locked:  true,
		},
		{
			Name:        "workloads-manage",
			DisplayName: "Manage Workloads",
			Context:     ContextProject,
			Rules: []Rule{
				ruleFor([]string{"deployments", "replicasets", "pods", "statefulsets", "daemonsets", "jobs", "cronjobs", "workloadyaml"}, allVerbs),
			},
			Builtin: true,
		},
	}
}

func allResources() []string {
	out := append([]string{}, businessResources...)
	out = append(out, globalManagementResources...)
	return out
}
