package rbac

import "strings"

const SystemAccountActorPrefix = "system://"

var systemAccountAllowedPrefixes = []string{
	"/api/workload/", "/api/cluster/", "/api/k8s/", "/api/config/",
	"/api/network/", "/api/storage/", "/api/observability/", "/api/fleet/",
	"/api/ops/", "/api/delivery/", "/api/catalog/", "/v1/", "/k8s/clusters/",
}

var systemAccountDeniedPrefixes = []string{
	"/api/cluster/import", "/api/cluster/import-kubeconfig", "/api/cluster/kubeconfig-contexts",
	"/api/cluster/clusters/import", "/api/security/", "/api/system/", "/api/auth/",
	"/api/provisioning/", "/api/overview", "/api/operation/",
}

var systemAccountAllowedVerbs = map[string]bool{
	"get": true, "list": true, "watch": true, "create": true, "update": true, "patch": true, "delete": true,
	"scale": true, "restart": true, "rollback": true, "upgrade": true, "install": true, "uninstall": true,
	"configure": true, "logs": true, "yaml": true, "values": true, "history": true, "diff": true,
	"test": true, "trigger": true, "toggle": true, "sync": true, "exec": true, "execTicket": true,
	"generateKubeconfig": true, "revokeKubeconfig": true, "values-schema": true, "remove-crds": true,
	"launch": true, "selfcheck": true, "events": true, "data": true, "report": true,
	"downloadLatestReport": true, "downloadAllReports": true, "references": true, "info": true,
}

// IsSystemAccount 判断 actor 是否属于 Rancher 风格的 system:// 系统账号身份。
func IsSystemAccount(actor string) bool {
	return strings.HasPrefix(strings.TrimSpace(actor), SystemAccountActorPrefix)
}

func systemAccountActionAllowed(path string, perm permission) (bool, string) {
	path = strings.TrimSpace(path)
	for _, prefix := range systemAccountDeniedPrefixes {
		if strings.HasPrefix(path, prefix) {
			return false, "系统账号无权访问该接口"
		}
	}
	allowedPath := false
	for _, prefix := range systemAccountAllowedPrefixes {
		if strings.HasPrefix(path, prefix) {
			allowedPath = true
			break
		}
	}
	if !allowedPath {
		return false, "系统账号动作不在白名单内"
	}
	if perm.Scope != ScopeCluster && perm.Scope != ScopeProject {
		return false, "系统账号仅允许集群或项目范围动作"
	}
	if !systemAccountAllowedVerbs[perm.Verb] {
		return false, "系统账号动作 " + perm.Verb + " 不在白名单内"
	}
	return true, ""
}
