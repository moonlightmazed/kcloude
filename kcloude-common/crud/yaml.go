package crud

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// yamlScalar 把 JSON 标量渲染成合法的 YAML 标量。
func yamlScalar(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(t)
	case float64:
		if math.Trunc(t) == t {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case json.Number:
		return t.String()
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case string:
		if yamlNeedsQuote(t) {
			return strconv.Quote(t)
		}
		return t
	default:
		return fmt.Sprint(t)
	}
}

func yamlNeedsQuote(s string) bool {
	if s == "" {
		return true
	}
	if s == "true" || s == "false" || s == "null" || s == "~" {
		return true
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return true
	}
	for i, r := range s {
		if r == '\n' || r == '\r' || r == '\t' || r == ':' || r == '#' || r == '"' || r == '\'' ||
			r == '{' || r == '}' || r == '[' || r == ']' || r == ',' || r == '&' || r == '*' ||
			r == '!' || r == '|' || r == '>' || r == '%' || r == '@' || r == '`' {
			return true
		}
		if i == 0 && (r == ' ' || r == '-') {
			return true
		}
	}
	return strings.HasSuffix(s, " ")
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func isEmptyContainer(v any) (string, bool) {
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 {
			return "{}", true
		}
	case []any:
		if len(t) == 0 {
			return "[]", true
		}
	}
	return "", false
}

func writeYAMLMap(b *strings.Builder, m map[string]any, indent int, firstPrefix string) {
	pad := strings.Repeat("  ", indent)
	keys := sortedKeys(m)
	for i, k := range keys {
		val := m[k]
		prefix := pad
		if i == 0 && firstPrefix != "" {
			prefix = pad + firstPrefix
		} else if firstPrefix != "" {
			prefix = pad + strings.Repeat(" ", len(firstPrefix))
		}
		if empty, ok := isEmptyContainer(val); ok {
			b.WriteString(prefix + k + ": " + empty + "\n")
			continue
		}
		switch val.(type) {
		case map[string]any, []any:
			b.WriteString(prefix + k + ":\n")
			writeYAMLValue(b, val, indent+1)
		default:
			b.WriteString(prefix + k + ": " + yamlScalar(val) + "\n")
		}
	}
}

func writeYAMLValue(b *strings.Builder, v any, indent int) {
	pad := strings.Repeat("  ", indent)
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 {
			b.WriteString(pad + "{}\n")
			return
		}
		writeYAMLMap(b, t, indent, "")
	case []any:
		if len(t) == 0 {
			b.WriteString(pad + "[]\n")
			return
		}
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				if len(m) == 0 {
					b.WriteString(pad + "- {}\n")
					continue
				}
				writeYAMLMap(b, m, indent, "- ")
				continue
			}
			if empty, ok := isEmptyContainer(item); ok {
				b.WriteString(pad + "- " + empty + "\n")
				continue
			}
			switch item.(type) {
			case []any:
				b.WriteString(pad + "-\n")
				writeYAMLValue(b, item, indent+1)
			default:
				b.WriteString(pad + "- " + yamlScalar(item) + "\n")
			}
		}
	default:
		b.WriteString(pad + yamlScalar(v) + "\n")
	}
}

// MarshalYAML 把 JSON 兼容的值序列化为可读 YAML（用于资源 YAML 预览接口）。
func MarshalYAML(v any) string {
	var b strings.Builder
	// 经过一次 JSON 往返，统一数字、数组和对象类型。
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v) + "\n"
	}
	var normalized any
	if err := json.Unmarshal(raw, &normalized); err != nil {
		return string(raw) + "\n"
	}
	writeYAMLValue(&b, normalized, 0)
	return b.String()
}

func resourceKind(module, resource string) (string, string) {
	kinds := map[string][2]string{
		"cluster/clusters":           {"kcloudde.io/v1alpha1", "Cluster"},
		"cluster/nodes":              {"v1", "Node"},
		"cluster/ops":                {"kcloudde.io/v1alpha1", "ClusterOperation"},
		"workload/deployments":       {"apps/v1", "Deployment"},
		"workload/pods":              {"v1", "Pod"},
		"workload/statefulsets":      {"apps/v1", "StatefulSet"},
		"workload/daemonsets":        {"apps/v1", "DaemonSet"},
		"workload/jobs":              {"batch/v1", "Job"},
		"workload/cronjobs":          {"batch/v1", "CronJob"},
		"workload/helm-apps":         {"kcloudde.io/v1alpha1", "HelmRelease"},
		"network/services":           {"v1", "Service"},
		"network/ingresses":          {"networking.k8s.io/v1", "Ingress"},
		"network/policies":           {"networking.k8s.io/v1", "NetworkPolicy"},
		"storage/volumes":            {"v1", "PersistentVolumeClaim"},
		"storage/classes":            {"storage.k8s.io/v1", "StorageClass"},
		"storage/snapshots":          {"snapshot.storage.k8s.io/v1", "VolumeSnapshot"},
		"config/configmaps":          {"v1", "ConfigMap"},
		"config/secrets":             {"v1", "Secret"},
		"config/hpas":                {"autoscaling/v2", "HorizontalPodAutoscaler"},
		"security/users":             {"kcloudde.io/v1alpha1", "User"},
		"security/roles":             {"kcloudde.io/v1alpha1", "Role"},
		"security/tenants":           {"kcloudde.io/v1alpha1", "Tenant"},
		"security/audit-logs":        {"kcloudde.io/v1alpha1", "AuditLog"},
		"security/checks":            {"kcloudde.io/v1alpha1", "SecurityCheck"},
		"observability/alert-rules":  {"kcloudde.io/v1alpha1", "AlertRule"},
		"observability/alert-events": {"kcloudde.io/v1alpha1", "AlertEvent"},
		"observability/logs":         {"kcloudde.io/v1alpha1", "LogEntry"},
		"ops/backups":                {"kcloudde.io/v1alpha1", "BackupPolicy"},
		"ops/inspections":            {"kcloudde.io/v1alpha1", "InspectionTask"},
		"delivery/gitops-apps":       {"kcloudde.io/v1alpha1", "GitOpsApplication"},
		"delivery/releases":          {"kcloudde.io/v1alpha1", "Release"},
		"operation/cost-rows":        {"kcloudde.io/v1alpha1", "CostRow"},
		"operation/invoices":         {"kcloudde.io/v1alpha1", "Invoice"},
		"operation/tickets":          {"kcloudde.io/v1alpha1", "Ticket"},
		"system/settings":            {"kcloudde.io/v1alpha1", "Setting"},
	}
	if pair, ok := kinds[module+"/"+resource]; ok {
		return pair[0], pair[1]
	}
	return "kcloudde.io/v1alpha1", strings.TrimSuffix(resource, "s")
}

func yamlAction(module, resource string, hidden []string) ActionFunc {
	return func(ctx context.Context, a *ActionContext) (map[string]any, error) {
		nameField := a.NameField
		if nameField == "" {
			nameField = "name"
		}
		name := ""
		if v, ok := a.Current[nameField]; ok && v != nil {
			name = fmt.Sprint(v)
		}
		if name == "" {
			if v, ok := a.Current["name"]; ok && v != nil {
				name = fmt.Sprint(v)
			}
		}
		spec := map[string]any{}
		for k, v := range a.Current {
			lower := strings.ToLower(k)
			if k == "_id" || lower == "passwordhash" || k == "mfaSecretEnc" || k == "mfaSecretPending" || k == "kubeconfigEnc" || k == "tokenHash" || contains(hidden, k) {
				continue
			}
			if lower == "data" && (module == "config" || resource == "configmaps" || resource == "secrets") {
				continue
			}
			spec[k] = v
		}
		apiVersion, kind := resourceKind(module, resource)
		doc := map[string]any{
			"apiVersion": apiVersion,
			"kind":       kind,
			"metadata": map[string]any{
				"name":     name,
				"resource": resource,
				"module":   module,
			},
			"spec": spec,
		}
		text := MarshalYAML(doc)
		lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		return map[string]any{
			"name":       name,
			"kind":       kind,
			"apiVersion": apiVersion,
			"yaml":       text,
			"lines":      lines,
		}, nil
	}
}
