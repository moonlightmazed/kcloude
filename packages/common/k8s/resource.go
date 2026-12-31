package k8s

import (
	"encoding/json"
	"strings"
)

// IsProtectedNamespace identifies Kubernetes and platform system namespaces
// that generic resource writes must never mutate without platform admin
// privileges.
func IsProtectedNamespace(namespace string) bool {
	namespace = strings.ToLower(strings.TrimSpace(namespace))
	if namespace == "" {
		return false
	}
	switch namespace {
	case "kube-system", "kube-public", "kube-node-lease", "kcloude-system",
		"local-path-storage", "cattle-system":
		return true
	}
	return strings.HasPrefix(namespace, "kube-") ||
		strings.HasPrefix(namespace, "kcloude-") ||
		strings.HasPrefix(namespace, "cattle-")
}

// PlatformAdminOnlyKind lists high-risk Kubernetes kinds whose generic raw
// manifest/CRUD writes are reserved for platform administrators. Domain APIs
// such as Rancher-style CRTB/PRTB remain available with their own validation.
func PlatformAdminOnlyKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "CustomResourceDefinition", "ValidatingWebhookConfiguration",
		"MutatingWebhookConfiguration", "ValidatingAdmissionPolicy",
		"ValidatingAdmissionPolicyBinding", "APIService", "PodSecurityPolicy":
		return true
	default:
		return false
	}
}

// RedactKubernetesObject returns a copy with Secret values masked. Generic
// lists, get responses and YAML diff/export use this helper; dedicated audited
// actions are the only way to reveal Secret values.
func RedactKubernetesObject(kind string, object map[string]any) map[string]any {
	raw, err := json.Marshal(object)
	if err != nil {
		return object
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return object
	}
	if strings.EqualFold(strings.TrimSpace(kind), "Secret") {
		mask := func(key string) {
			if values, ok := out[key].(map[string]any); ok {
				for name := range values {
					values[name] = "***"
				}
			}
		}
		mask("data")
		mask("stringData")
	}
	return out
}
