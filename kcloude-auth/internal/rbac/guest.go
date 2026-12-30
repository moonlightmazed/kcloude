package rbac

import (
	"net/http"
	"strings"
)

const GuestUsername = "guest"

var guestCreateResources = []string{
	"clusters", "cloudcredentials", "machineconfigs", "machines", "clustertemplates", "clustertemplaterevisions",
	"deployments", "statefulsets", "daemonsets", "jobs", "cronjobs", "pods", "replicasets", "helmapps", "helm-operations",
	"services", "ingresses", "networkpolicies", "istiovirtualservices", "istiodestinationrules",
	"persistentvolumeclaims", "persistentvolumes", "storageclasses", "volumesnapshots", "snapshotclasses",
	"configmaps", "secrets", "horizontalpodautoscalers", "projectresources", "serviceaccounts",
	"projects", "namespaces", "resourcequotas",
	"prometheusrules", "servicemonitors", "podmonitors", "alertmanagerconfigs", "alertmanagersilences",
	"loggingflows", "loggingoutputs", "clusterloggingflows", "clusterloggingoutputs",
	"gatekeepertemplates", "gatekeeperconstraints",
	"releases", "tickets", "backups", "clusterscans", "catalog-repos",
}

func IsGuestActor(actor string) bool {
	return strings.EqualFold(strings.TrimSpace(actor), GuestUsername)
}

func guestVerbAllowed(verb string) bool {
	switch strings.ToLower(strings.TrimSpace(verb)) {
	case "get", "list", "watch", "create":
		return true
	}
	return false
}

func guestSelfRequestAllowed(method, path string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return true
	}
	path = strings.TrimSpace(path)
	return path == "/api/security/profile/logout" ||
		(strings.HasPrefix(path, "/api/auth/providers/") && strings.HasSuffix(path, "/logout"))
}
