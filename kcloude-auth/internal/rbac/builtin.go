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
	"istiovirtualservices", "istiodestinationrules",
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
	"crds", "apiservices", "machines", "clustertools",
	"gatekeepertemplates", "gatekeeperconstraints",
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
			Name:        "guest",
			DisplayName: "Guest",
			Description: "游客：可查看全部功能并创建业务资源，不可修改或删除",
			Rules: []Rule{
				ruleFor([]string{"*"}, readVerbs),
				ruleFor(guestCreateResources, []string{"create"}),
			},
			Builtin: true,
		},
		{
			Name:        "user",
			DisplayName: "User",
			Description: "Rancher 基础用户角色",
			Rules: []Rule{
				ruleFor([]string{"overview", "profile", "authsettings"}, readVerbs),
				ruleFor([]string{"settings", "catalog-repos", "notifications"}, readVerbs),
			},
			NewUserDefault: true,
			Builtin:        true,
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
		{
			Name:        "restricted-admin",
			DisplayName: "Restricted Administrator",
			Description: "受限管理员：可管理业务资源与集群，但不能管理全局管理员与全局角色",
			Rules: []Rule{
				ruleFor(businessResources, allVerbs),
				ruleFor([]string{"settings", "features", "psatemplates", "catalog-repos", "notifications", "auditlogs", "tokens", "license", "operations", "overview", "profile", "authsettings", "principals", "groups", "groupmembers", "authconfigs", "fleet-settings", "fleet-workspaces", "fleet-gitrepos", "fleet-bundles", "fleet-bundle-deployments", "fleet-cluster-groups", "fleet-clusters", "resourcesets", "platformbackups", "platformrestores", "cloudcredentials", "nodedrivers", "kontainerdrivers", "clustertemplates", "clustertemplaterevisions"}, allVerbs),
				ruleFor([]string{"users", "globalroles", "globalrolebindings", "roletemplates"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "user-base",
			DisplayName: "User Base",
			Description: "基础登录用户角色",
			Rules: []Rule{
				ruleFor([]string{"overview", "profile", "authsettings", "settings", "catalog-repos", "notifications"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "clusters-create",
			DisplayName: "Create Clusters",
			Description: "创建和读取集群、云凭据、机器配置与节点驱动",
			Rules: []Rule{
				ruleFor([]string{"clusters", "cloudcredentials", "machineconfigs"}, writeVerbs),
				ruleFor([]string{"nodedrivers", "kontainerdrivers", "clustertemplates", "clustertemplaterevisions"}, readVerbs),
			},
			Builtin: true,
		},
		{
			Name:        "nodedrivers-manage",
			DisplayName: "Manage Node Drivers",
			Description: "管理节点驱动",
			Rules:       []Rule{ruleFor([]string{"nodedrivers"}, allVerbs)},
			Builtin:     true,
		},
		{
			Name:        "kontainerdrivers-manage",
			DisplayName: "Manage Kontainer Drivers",
			Description: "管理托管集群驱动",
			Rules:       []Rule{ruleFor([]string{"kontainerdrivers"}, allVerbs)},
			Builtin:     true,
		},
		{
			Name:        "features-manage",
			DisplayName: "Manage Features",
			Description: "管理 Feature Flag",
			Rules:       []Rule{ruleFor([]string{"features"}, allVerbs)},
			Builtin:     true,
		},
		{
			Name:        "clustertemplates-create",
			DisplayName: "Create Cluster Templates",
			Description: "管理集群模板",
			Rules:       []Rule{ruleFor([]string{"clustertemplates"}, allVerbs)},
			Builtin:     true,
		},
		{
			Name:        "clustertemplaterevisions-create",
			DisplayName: "Create Cluster Template Revisions",
			Description: "管理集群模板修订",
			Rules:       []Rule{ruleFor([]string{"clustertemplaterevisions"}, allVerbs)},
			Builtin:     true,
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
				ruleFor([]string{"clusters", "nodes", "machines", "clusterops", "projects", "namespaces", "resourcequotas", "clusterroletemplatebindings", "storageclasses", "ingressclasses", "persistentvolumes", "clusterscans", "scanprofiles", "scanbenchmarks", "scanreports", "certificates", "clustertools", "gatekeepertemplates", "gatekeeperconstraints"}, readVerbs),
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
					"istiovirtualservices", "istiodestinationrules",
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
		{
			Name: "create-ns", DisplayName: "Create Namespaces", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"namespaces"}, writeVerbs)}, Builtin: true,
		},
		{
			Name: "workloads-view", DisplayName: "View Workloads", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"deployments", "replicasets", "pods", "statefulsets", "daemonsets", "jobs", "cronjobs", "workloadyaml"}, readVerbs)}, Builtin: true,
		},
		{
			Name: "ingress-manage", DisplayName: "Manage Ingresses", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"ingresses"}, allVerbs)}, Builtin: true,
		},
		{
			Name: "ingress-view", DisplayName: "View Ingresses", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"ingresses"}, readVerbs)}, Builtin: true,
		},
		{
			Name: "services-manage", DisplayName: "Manage Services", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"services"}, allVerbs)}, Builtin: true,
		},
		{
			Name: "services-view", DisplayName: "View Services", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"services"}, readVerbs)}, Builtin: true,
		},
		{
			Name: "secrets-manage", DisplayName: "Manage Secrets", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"secrets"}, allVerbs)}, Builtin: true,
		},
		{
			Name: "secrets-view", DisplayName: "View Secrets", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"secrets"}, readVerbs)}, Builtin: true,
		},
		{
			Name: "configmaps-manage", DisplayName: "Manage ConfigMaps", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"configmaps"}, allVerbs)}, Builtin: true,
		},
		{
			Name: "configmaps-view", DisplayName: "View ConfigMaps", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"configmaps"}, readVerbs)}, Builtin: true,
		},
		{
			Name: "persistentvolumeclaims-manage", DisplayName: "Manage PVCs", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"persistentvolumeclaims"}, allVerbs)}, Builtin: true,
		},
		{
			Name: "persistentvolumeclaims-view", DisplayName: "View PVCs", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"persistentvolumeclaims"}, readVerbs)}, Builtin: true,
		},
		{
			Name: "serviceaccounts-manage", DisplayName: "Manage ServiceAccounts", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"serviceaccounts"}, allVerbs)}, Builtin: true,
		},
		{
			Name: "serviceaccounts-view", DisplayName: "View ServiceAccounts", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"serviceaccounts"}, readVerbs)}, Builtin: true,
		},
		{
			Name: "projectroletemplatebindings-manage", DisplayName: "Manage Project Members", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"projectroletemplatebindings"}, allVerbs)}, Builtin: true,
		},
		{
			Name: "projectroletemplatebindings-view", DisplayName: "View Project Members", Context: ContextProject,
			Rules: []Rule{ruleFor([]string{"projectroletemplatebindings"}, readVerbs)}, Builtin: true,
		},
		{
			Name: "project-monitoring-readonly", DisplayName: "Project Monitoring Read-only", Context: ContextProject,
			Rules: []Rule{ruleFor(monitoringReadResources, readVerbs)}, Builtin: true,
		},
		{
			Name: "events-view", DisplayName: "View Events", Context: ContextCluster,
			Rules: []Rule{ruleFor([]string{"events"}, readVerbs)}, Builtin: true,
		},
	}
}

func allResources() []string {
	out := append([]string{}, businessResources...)
	out = append(out, globalManagementResources...)
	return out
}
