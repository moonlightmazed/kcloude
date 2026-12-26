package k8s

import "strings"

// restrictedNamespacedKinds 是非管理员不允许通过 YAML/GitOps 应用的命名空间级资源：
// 它们可以提权（RBAC、ServiceAccount 令牌）或改变集群准入行为。
var restrictedNamespacedKinds = map[string]bool{
	"Role":                           true,
	"RoleBinding":                    true,
	"ServiceAccount":                 true,
	"PodSecurityPolicy":              true,
	"ValidatingWebhookConfiguration": true,
	"MutatingWebhookConfiguration":   true,
}

// RestrictedManifestReason 判断非管理员是否允许应用该资源；返回空串表示允许，否则返回拒绝原因。
// 集群级资源（Node、Namespace、CRD、ClusterRole 等）一律仅管理员可应用。
func RestrictedManifestReason(kind string, namespaced bool) string {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return "资源缺少 kind"
	}
	if !namespaced {
		return "非管理员不允许应用集群级资源 " + kind
	}
	if restrictedNamespacedKinds[kind] {
		return "非管理员不允许应用可能提权的资源 " + kind
	}
	return ""
}

// IsNamespacedKind 判断常见内置资源是否为命名空间级；未知类型按命名空间级处理，
// 调用方应同时用 discovery 信息覆盖。
func IsNamespacedKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "Namespace", "Node", "PersistentVolume", "ClusterRole", "ClusterRoleBinding",
		"StorageClass", "CustomResourceDefinition", "ClusterIssuer", "PriorityClass",
		"ValidatingWebhookConfiguration", "MutatingWebhookConfiguration", "APIService",
		"IngressClass", "RuntimeClass", "CSIDriver", "VolumeAttachment", "PodSecurityPolicy":
		return false
	}
	return true
}
