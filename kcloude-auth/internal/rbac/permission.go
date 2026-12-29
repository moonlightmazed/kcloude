package rbac

import (
	"net/http"
	"strings"
)

var readOnlyPostActions = map[string]bool{
	"yaml": true, "logs": true, "events": true, "history": true, "test": true,
	"report": true, "related-logs": true, "tls": true, "selfcheck": true,
	"data": true, "diff": true, "values": true,
	"references": true, "info": true,
	"downloadLatestReport": true, "downloadAllReports": true,
}

var destructiveActions = map[string]bool{
	"uninstall": true,
	"delete":    true,
	"remove":    true,
	"purge":     true,
}

var resourceAlias = map[string]string{
	"clusters": "clusters", "nodes": "nodes", "ops": "clusterops",
	"deployments": "deployments", "pods": "pods", "statefulsets": "statefulsets",
	"daemonsets": "daemonsets", "jobs": "jobs", "cronjobs": "cronjobs",
	"replicasets": "replicasets", "helm-apps": "helmapps",
	"services": "services", "ingresses": "ingresses", "policies": "networkpolicies",
	"volumes": "persistentvolumeclaims", "classes": "storageclasses", "snapshots": "volumesnapshots",
	"persistent-volumes": "persistentvolumes", "snapshot-classes": "snapshotclasses",
	"configmaps": "configmaps", "secrets": "secrets", "hpas": "horizontalpodautoscalers",
	"project-resources": "projectresources", "serviceaccounts": "serviceaccounts",
	"users": "users", "roles": "roles", "audit-logs": "auditlogs",
	"tenants":        "tenants",
	"role-templates": "roletemplates", "global-roles": "globalroles",
	"global-role-bindings":           "globalrolebindings",
	"cluster-role-template-bindings": "clusterroletemplatebindings",
	"project-role-template-bindings": "projectroletemplatebindings",
	"projects":                       "projects", "project-namespaces": "namespaces", "project-quotas": "resourcequotas",
	"auth-configs": "authconfigs", "principals": "principals",
	"groups": "groups", "group-members": "groupmembers",
	"alert-events": "alerts", "logs": "logs",
	"backups": "backups", "resource-sets": "resourcesets",
	"platform-backups": "platformbackups", "platform-restores": "platformrestores",
	"cluster-scans": "clusterscans", "scan-profiles": "scanprofiles",
	"scan-benchmarks": "scanbenchmarks", "scan-reports": "scanreports",
	"psa-templates": "psatemplates", "certificates": "certificates",
	"releases":  "releases",
	"cost-rows": "costrows", "invoices": "invoices", "tickets": "tickets",
	"settings": "settings", "tokens": "tokens", "webhook-config": "notifications", "license": "license",
	"cloud-credentials": "cloudcredentials", "node-drivers": "nodedrivers",
	"kontainer-drivers": "kontainerdrivers",
	"cluster-tools":     "clustertools", "istio-virtual-services": "istiovirtualservices",
	"istio-destination-rules": "istiodestinationrules", "gatekeeper-templates": "gatekeepertemplates",
	"gatekeeper-constraints": "gatekeeperconstraints",
	"machine-configs":        "machineconfigs", "cluster-templates": "clustertemplates",
	"cluster-template-revisions": "clustertemplaterevisions",
}

var fleetResourceAlias = map[string]string{
	"fleet-settings":     "fleet-settings",
	"workspaces":         "fleet-workspaces",
	"git-repos":          "fleet-gitrepos",
	"bundles":            "fleet-bundles",
	"bundle-deployments": "fleet-bundle-deployments",
	"cluster-groups":     "fleet-cluster-groups",
	"clusters":           "fleet-clusters",
}

// PermissionForRequest 将 Kcloude HTTP 路由映射为 Rancher 风格资源/动作。
func PermissionForRequest(method, path string) permission {
	method = strings.ToUpper(strings.TrimSpace(method))
	path = strings.TrimSpace(path)
	if strings.HasPrefix(path, "/api/observability/") {
		if perm, ok := observabilityPermissionForRequest(method, path); ok {
			return perm
		}
	}
	if path == "/api/overview" || path == "/api/overview/metrics" {
		return permission{Resource: "overview", Verb: "get", Scope: ScopeGlobal}
	}
	if strings.HasPrefix(path, "/api/security/profile/") {
		if method == http.MethodGet {
			return permission{Resource: "profile", Verb: "get", Scope: ScopeSelf}
		}
		return permission{Resource: "profile", Verb: "update", Scope: ScopeSelf}
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/api/auth/providers/") && strings.HasSuffix(path, "/logout") {
		return permission{Resource: "profile", Verb: "update", Scope: ScopeSelf}
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/api/cluster/clusters/") && strings.HasSuffix(path, "/generateKubeconfig") {
		// Rancher cluster members may download a kubeconfig scoped to their own
		// identity; downstream Kubernetes RBAC still enforces the actual verbs.
		return permission{Resource: "clusters", Verb: "get", Scope: ScopeCluster, SelfKubeconfig: true}
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/api/cluster/clusters/") && strings.HasSuffix(path, "/revokeKubeconfig") {
		return permission{Resource: "clusters", Verb: "get", Scope: ScopeCluster, SelfKubeconfig: true}
	}
	if method == http.MethodGet && strings.HasPrefix(path, "/api/cluster/clusters/") && strings.HasSuffix(path, "/kubeconfigs") {
		return permission{Resource: "clusters", Verb: "get", Scope: ScopeCluster, SelfKubeconfig: true}
	}
	if path == "/api/k8s/discovery" || path == "/api/k8s/openapi" || strings.HasPrefix(path, "/api/k8s/openapi/") {
		return permission{Resource: "clusters", Verb: "get", Scope: ScopeCluster, SelfKubeconfig: true}
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/api/config/secrets/") && strings.HasSuffix(path, "/values") {
		return permission{Resource: "secrets", Verb: "get", Scope: ScopeProject}
	}
	if strings.HasPrefix(path, "/api/k8s/crds") {
		return permission{Resource: "crds", Verb: methodVerb(method, len(strings.Split(strings.Trim(path, "/"), "/")) > 3, false, nil), Scope: ScopeCluster}
	}
	if path == "/api/k8s/apiservices" {
		return permission{Resource: "apiservices", Verb: "get", Scope: ScopeCluster}
	}
	if path == "/api/k8s/events" || path == "/api/k8s/events/ticket" {
		return permission{Resource: "events", Verb: "list", Scope: ScopeProject}
	}
	if path == "/api/k8s/resources/apply" && method == http.MethodPost {
		return permission{Resource: "k8sresources", Verb: "create", Scope: ScopeProject}
	}
	if path == "/api/k8s/resources/diff" && method == http.MethodPost {
		return permission{Resource: "k8sresources", Verb: "get", Scope: ScopeProject}
	}
	if strings.HasPrefix(path, "/api/k8s/resources/") {
		parts := strings.Split(strings.Trim(path, "/"), "/")
		// api/k8s/resources/{group}/{version}/{resource}[/{name}]
		if len(parts) >= 6 {
			return permission{Resource: parts[5], Verb: methodVerb(method, len(parts) >= 7, false, parts), Scope: ScopeProject}
		}
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/api/security/project-namespaces/") && strings.HasSuffix(path, "/psa") {
		return permission{Resource: "namespaces", Verb: "updatepsa", Scope: ScopeProject}
	}
	if method == http.MethodGet && strings.HasPrefix(path, "/api/cluster/clusters/") && strings.HasSuffix(path, "/certificates") {
		return permission{Resource: "certificates", Verb: "get", Scope: ScopeCluster}
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch path {
	case "/api/security/profile":
		return permission{Resource: "profile", Verb: methodVerbSelf(method), Scope: ScopeSelf}
	case "/api/security/auth-settings":
		return permission{Resource: "authsettings", Verb: "get", Scope: ScopeGlobal}
	case "/api/cluster/certificates":
		return permission{Resource: "certificates", Verb: "get", Scope: ScopeGlobal}
	case "/api/cluster/import-kubeconfig":
		return permission{Resource: "clusters", Verb: "create", Scope: ScopeGlobal}
	case "/api/cluster/import":
		return permission{Resource: "clusters", Verb: "create", Scope: ScopeGlobal}
	case "/api/cluster/kubeconfig-contexts":
		return permission{Resource: "clusters", Verb: "get", Scope: ScopeGlobal}
	case "/api/workload/namespaces":
		return permission{Resource: "namespaces", Verb: "list", Scope: ScopeProject}
	case "/api/workload/yaml":
		return permission{Resource: "workloadyaml", Verb: "create", Scope: ScopeProject}
	case "/api/network/controllers":
		return permission{Resource: "ingresscontrollers", Verb: "get", Scope: ScopeProject}
	case "/api/ops/backup-repository":
		return permission{Resource: "backups", Verb: "get", Scope: ScopeProject}
	case "/api/operation/metering/refresh":
		return permission{Resource: "costrows", Verb: "update", Scope: ScopeGlobal}
	case "/api/system/notifications/test", "/api/system/webhook/test":
		return permission{Resource: "notifications", Verb: "update", Scope: ScopeGlobal}
	case "/api/system/tokens/revoke":
		return permission{Resource: "tokens", Verb: "delete", Scope: ScopeSelf}
	}
	if strings.HasPrefix(path, "/api/system/tokens") {
		return permission{Resource: "tokens", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeSelf}
	}
	if strings.HasPrefix(path, "/api/system/notifications") {
		return permission{Resource: "notifications", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeSelf}
	}
	if strings.HasPrefix(path, "/api/system/features") {
		if method == http.MethodGet {
			return permission{Resource: "features", Verb: "get", Scope: ScopeSelf}
		}
		return permission{Resource: "features", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeGlobal}
	}
	if path == "/api/system/settings-registry" {
		return permission{Resource: "settings", Verb: "get", Scope: ScopeGlobal}
	}
	if strings.HasPrefix(path, "/api/workload/cluster-tools") {
		if method == http.MethodGet {
			return permission{Resource: "clustertools", Verb: "get", Scope: ScopeCluster}
		}
		parts := strings.Split(strings.Trim(path, "/"), "/")
		action := ""
		if len(parts) >= 4 {
			action = parts[len(parts)-1]
		}
		switch action {
		case "install", "upgrade", "configure":
			return permission{Resource: "clustertools", Verb: "update", Scope: ScopeCluster}
		case "uninstall", "remove-crds":
			return permission{Resource: "clustertools", Verb: "delete", Scope: ScopeCluster}
		case "launch":
			return permission{Resource: "clustertools", Verb: "update", Scope: ScopeCluster}
		}
		return permission{Resource: "clustertools", Verb: "get", Scope: ScopeCluster}
	}
	if strings.HasPrefix(path, "/api/config/gatekeeper-constraints") {
		verb := methodVerb(method, len(strings.Split(strings.Trim(path, "/"), "/")) > 3, false, nil)
		return permission{Resource: "gatekeeperconstraints", Verb: verb, Scope: ScopeCluster}
	}
	if strings.HasPrefix(path, "/api/provisioning/") {
		if perm, ok := provisioningPermissionForRequest(method, path); ok {
			return perm
		}
	}
	if len(parts) < 3 || parts[0] != "api" {
		return permission{}
	}
	module, rawResource := parts[1], parts[2]
	resource, ok := resourceAlias[rawResource]
	if module == "fleet" {
		if fleetResource, exists := fleetResourceAlias[rawResource]; exists {
			resource = fleetResource
			ok = true
		}
	}
	if !ok {
		resource = rawResource
	}
	verb := methodVerb(method, len(parts) > 3, len(parts) > 4, parts)
	scope := resourceScope(module, rawResource, resource)
	return permission{Resource: resource, Verb: verb, Scope: scope}
}

func provisioningPermissionForRequest(method, path string) (permission, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 3 || parts[0] != "api" || parts[1] != "provisioning" {
		return permission{}, false
	}
	resource := parts[2]
	switch resource {
	case "kdm":
		if len(parts) >= 4 && parts[3] == "refresh" && method == http.MethodPost {
			return permission{Resource: "settings", Verb: "update", Scope: ScopeGlobal}, true
		}
		if method == http.MethodGet {
			return permission{Resource: "kdm", Verb: "get", Scope: ScopeSelf}, true
		}
		return permission{Resource: "kdm", Verb: methodVerb(method, false, true, parts), Scope: ScopeGlobal}, true
	case "clusters":
		if method == http.MethodPost && (len(parts) == 3 || (len(parts) == 4 && (parts[3] == "fromTemplate" || parts[3] == "importYaml"))) {
			return permission{Resource: "clusters", Verb: "create", Scope: ScopeGlobal}, true
		}
		return permission{Resource: "clusters", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeCluster}, true
	case "machines":
		return permission{Resource: "machines", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeCluster}, true
	case "cloud-credentials":
		return permission{Resource: "cloudcredentials", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeGlobal}, true
	case "node-drivers":
		return permission{Resource: "nodedrivers", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeGlobal}, true
	case "kontainer-drivers":
		return permission{Resource: "kontainerdrivers", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeGlobal}, true
	case "machine-configs":
		return permission{Resource: "machineconfigs", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeGlobal}, true
	case "cluster-templates":
		return permission{Resource: "clustertemplates", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeGlobal}, true
	case "cluster-template-revisions":
		return permission{Resource: "clustertemplaterevisions", Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeGlobal}, true
	}
	return permission{Resource: resource, Verb: methodVerb(method, len(parts) > 3, len(parts) > 4, parts), Scope: ScopeGlobal}, true
}

func observabilityPermissionForRequest(method, path string) (permission, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 3 || parts[0] != "api" || parts[1] != "observability" {
		return permission{}, false
	}
	resource := parts[2]
	verb := methodVerb(method, len(parts) > 3, len(parts) > 4, parts)
	switch resource {
	case "stacks":
		if len(parts) == 4 {
			switch parts[3] {
			case "install":
				return permission{Resource: "monitoringstacks", Verb: "update", Scope: ScopeCluster}, true
			case "uninstall", "remove-crds":
				return permission{Resource: "monitoringstacks", Verb: "delete", Scope: ScopeCluster}, true
			case "configure":
				// 编辑集群级默认通知等 chart 值，属于组件配置，集群所有者即可操作。
				return permission{Resource: "monitoringstacks", Verb: "update", Scope: ScopeCluster}, true
			}
		}
		return permission{Resource: "monitoringstacks", Verb: verb, Scope: ScopeCluster}, true
	case "monitoring":
		if len(parts) >= 4 {
			switch parts[3] {
			case "query", "query_range", "overview":
				return permission{Resource: "monitoringqueries", Verb: verb, Scope: ScopeProject}, true
			}
		}
	case "alertmanager":
		if len(parts) < 4 {
			return permission{Resource: "alertmanager", Verb: verb, Scope: ScopeProject}, true
		}
		switch parts[3] {
		case "alerts":
			if method == http.MethodGet && len(parts) == 4 {
				return permission{Resource: "alerts", Verb: "list", Scope: ScopeProject}, true
			}
			return permission{Resource: "alerts", Verb: verb, Scope: ScopeProject}, true
		case "silences":
			if method == http.MethodGet && len(parts) == 4 {
				return permission{Resource: "alertmanagersilences", Verb: "list", Scope: ScopeProject}, true
			}
			return permission{Resource: "alertmanagersilences", Verb: verb, Scope: ScopeProject}, true
		case "sync":
			return permission{Resource: "alerts", Verb: "update", Scope: ScopeProject}, true
		}
	case "log-flows":
		return permission{Resource: "loggingflows", Verb: verb, Scope: ScopeProject}, true
	case "log-outputs":
		return permission{Resource: "loggingoutputs", Verb: verb, Scope: ScopeProject}, true
	case "cluster-log-flows":
		return permission{Resource: "clusterloggingflows", Verb: verb, Scope: ScopeCluster}, true
	case "cluster-log-outputs":
		return permission{Resource: "clusterloggingoutputs", Verb: verb, Scope: ScopeCluster}, true
	case "logging-instances":
		return permission{Resource: "logginginstances", Verb: verb, Scope: ScopeCluster}, true
	case "events":
		return permission{Resource: "events", Verb: verb, Scope: ScopeProject}, true
	case "grafana":
		// 签发 Grafana 入口票据属于只读访问，实际代理仍以调用者身份经过 Kubernetes 服务代理鉴权。
		return permission{Resource: "monitoringqueries", Verb: "get", Scope: ScopeProject}, true
	case "logs":
		return permission{Resource: "logs", Verb: verb, Scope: ScopeProject}, true
	case "prometheus-rules":
		return permission{Resource: "prometheusrules", Verb: verb, Scope: ScopeProject}, true
	case "alert-events":
		return permission{Resource: "alerts", Verb: verb, Scope: ScopeProject}, true
	case "service-monitors":
		return permission{Resource: "servicemonitors", Verb: verb, Scope: ScopeProject}, true
	case "pod-monitors":
		return permission{Resource: "podmonitors", Verb: verb, Scope: ScopeProject}, true
	case "alertmanager-configs":
		return permission{Resource: "alertmanagerconfigs", Verb: verb, Scope: ScopeProject}, true
	}
	return permission{}, false
}

func methodVerbSelf(method string) string {
	if method == http.MethodGet {
		return "get"
	}
	return "update"
}

func methodVerb(method string, hasID bool, hasAction bool, parts []string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		if hasID {
			return "get"
		}
		return "list"
	case http.MethodPost:
		if hasAction && len(parts) > 4 {
			action := parts[len(parts)-1]
			if readOnlyPostActions[action] {
				return "get"
			}
			if destructiveActions[action] {
				return "delete"
			}
			return "update"
		}
		if strings.HasSuffix(strings.Join(parts, "/"), "/scan") ||
			strings.HasSuffix(strings.Join(parts, "/"), "/import-kubeconfig") {
			return "create"
		}
		return "create"
	case http.MethodPut, http.MethodPatch:
		return "update"
	case http.MethodDelete:
		return "delete"
	default:
		return strings.ToLower(method)
	}
}

// knownAPIModules 列出已登记授权映射的 API 模块（/api/<module>/...）。
// 新增模块必须在这里登记，并在 resourceScope 中声明作用域；未登记的模块默认拒绝。
var knownAPIModules = map[string]bool{
	"auth": true, "cluster": true, "config": true, "delivery": true, "fleet": true,
	"k8s": true, "network": true, "observability": true, "operation": true, "ops": true,
	"overview": true, "security": true, "storage": true, "system": true, "workload": true,
	"provisioning": true,
}

func resourceScope(module, rawResource, resource string) string {
	switch module {
	case "auth", "overview":
		return ScopeGlobal
	case "cluster":
		if rawResource == "clusters" {
			return ScopeCluster
		}
		if rawResource == "import-kubeconfig" || rawResource == "psa-templates" || rawResource == "certificates" {
			return ScopeGlobal
		}
		return ScopeCluster
	case "security":
		switch rawResource {
		case "project-namespaces", "project-quotas", "project-role-template-bindings":
			return ScopeProject
		case "projects":
			return ScopeCluster
		default:
			return ScopeGlobal
		}
	case "operation":
		if rawResource == "cost-rows" {
			return ScopeProject
		}
		return ScopeGlobal
	case "observability":
		if resource == "logs" {
			return ScopeProject
		}
		return ScopeCluster
	case "ops":
		if rawResource == "backups" {
			return ScopeProject
		}
		if rawResource == "resource-sets" || rawResource == "platform-backups" || rawResource == "platform-restores" {
			return ScopeGlobal
		}
		return ScopeCluster
	case "delivery":
		return ScopeProject
	case "workload", "network", "storage", "config":
		if module == "workload" && rawResource == "catalog-repos" {
			return ScopeGlobal
		}
		if module == "workload" && rawResource == "cluster-tools" {
			return ScopeCluster
		}
		if module == "config" && (rawResource == "gatekeeper-templates" || rawResource == "gatekeeper-constraints") {
			return ScopeCluster
		}
		if rawResource == "classes" {
			return ScopeCluster
		}
		return ScopeProject
	case "system":
		return ScopeGlobal
	case "provisioning":
		if rawResource == "clusters" || rawResource == "machines" {
			return ScopeCluster
		}
		return ScopeGlobal
	case "k8s":
		return ScopeProject
	case "fleet":
		if resource == "fleet-settings" {
			return ScopeGlobal
		}
		return ScopeFleetWorkspace
	default:
		return ScopeUnknown
	}
}
