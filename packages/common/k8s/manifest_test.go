package k8s

import "testing"

// 非管理员只能应用命名空间级且不可提权的资源：这是 YAML 导入与 GitOps 共用的判定。
func TestRestrictedManifestReason(t *testing.T) {
	cases := []struct {
		kind       string
		namespaced bool
		restricted bool
	}{
		{"Deployment", true, false},
		{"Service", true, false},
		{"ConfigMap", true, false},
		{"", true, true},             // 缺少 kind
		{"Node", false, true},        // 集群级
		{"Namespace", false, true},   // 集群级
		{"ClusterRole", false, true}, // 集群级
		{"CustomResourceDefinition", false, true},
		{"Role", true, true},                             // 命名空间级但可提权
		{"RoleBinding", true, true},                      // 命名空间级但可提权
		{"ServiceAccount", true, true},                   // 可创建令牌
		{" ValidatingWebhookConfiguration ", true, true}, // 命名空间写错也应拒绝
	}
	for _, c := range cases {
		reason := RestrictedManifestReason(c.kind, c.namespaced)
		if (reason != "") != c.restricted {
			t.Errorf("RestrictedManifestReason(%q, %v) = %q, 期望受限=%v", c.kind, c.namespaced, reason, c.restricted)
		}
	}
}

func TestIsNamespacedKind(t *testing.T) {
	clusterScoped := []string{"Namespace", "Node", "PersistentVolume", "ClusterRole", "ClusterRoleBinding", "StorageClass",
		"CustomResourceDefinition", "ClusterIssuer", "PriorityClass", "ValidatingWebhookConfiguration", "MutatingWebhookConfiguration",
		"APIService", "IngressClass", "RuntimeClass", "CSIDriver", "VolumeAttachment", "PodSecurityPolicy"}
	for _, kind := range clusterScoped {
		if IsNamespacedKind(kind) {
			t.Errorf("%s 是集群级资源，不应被判定为命名空间级", kind)
		}
	}
	for _, kind := range []string{"Pod", "Deployment", "Service", "ConfigMap", "Secret", "Ingress", "NetworkPolicy", "SomeCustomKind"} {
		if !IsNamespacedKind(kind) {
			t.Errorf("%s 应被判定为命名空间级（未知类型也按命名空间级处理）", kind)
		}
	}
	if !IsNamespacedKind(" Pod ") {
		t.Error("类型名前后空白应被忽略")
	}
}
