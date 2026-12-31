package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/cloudwego/hertz/pkg/app/server"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	kubeclient "kcloude/kcloude-common/k8s"
)

const (
	projectQuotaLabel   = "kcloude.io/project-id"
	projectQuotaScope   = "kcloude.io/quota-scope"
	projectQuotaAnnoKey = "field.cattle.io/resourceQuota"
	managedQuotaPrefix  = "kcloude-project-"
	managedLimitPrefix  = "kcloude-container-default-"
)

func registerLiveResources(h *server.Hertz) {
	kubeclient.RegisterLiveResource(h, kubeclient.LiveResourceConfig{
		Module: "config", Resource: "poddisruptionbudgets",
		GVR:  schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"},
		Kind: "PodDisruptionBudget", Namespaced: true, Summary: podDisruptionBudgetSummary,
	})
	kubeclient.RegisterLiveResource(h, kubeclient.LiveResourceConfig{
		Module: "config", Resource: "limitranges",
		GVR:  schema.GroupVersionResource{Version: "v1", Resource: "limitranges"},
		Kind: "LimitRange", Namespaced: true, Summary: limitRangeSummary,
		WriteGuard: projectPolicyWriteGuard,
	})
	kubeclient.RegisterLiveResource(h, kubeclient.LiveResourceConfig{
		Module: "config", Resource: "resourcequotas",
		GVR:  schema.GroupVersionResource{Version: "v1", Resource: "resourcequotas"},
		Kind: "ResourceQuota", Namespaced: true, Summary: resourceQuotaSummary,
		WriteGuard: projectPolicyWriteGuard,
	})
}

// projectPolicyWriteGuard keeps the Project quota/default LimitRange
// reconciler authoritative. User-owned additional policies remain writable,
// but deleting or mutating controller-owned objects would bypass the Project
// quota and container-default invariants.
func projectPolicyWriteGuard(desired, existing *unstructured.Unstructured, _ string) error {
	for _, object := range []*unstructured.Unstructured{existing, desired} {
		if object == nil {
			continue
		}
		name := strings.TrimSpace(object.GetName())
		if strings.HasPrefix(name, managedQuotaPrefix) || strings.HasPrefix(name, managedLimitPrefix) {
			return fmt.Errorf("%s 由 Project 配额与默认 LimitRange 控制器管理，请通过项目配额配置修改", name)
		}
		labels := object.GetLabels()
		if _, ok := labels[projectQuotaLabel]; ok {
			return fmt.Errorf("%s 由 Project 配额控制器管理，不能通过普通策略接口修改或删除", name)
		}
		if _, ok := labels[projectQuotaScope]; ok {
			return fmt.Errorf("%s 由 Project 配额控制器管理，不能通过普通策略接口修改或删除", name)
		}
		if _, ok := object.GetAnnotations()[projectQuotaAnnoKey]; ok {
			return fmt.Errorf("%s 携带 Project 配额请求注解，不能通过普通策略接口修改或删除", name)
		}
	}
	return nil
}

func podDisruptionBudgetSummary(object map[string]any, _ string) map[string]any {
	spec, _ := object["spec"].(map[string]any)
	status, _ := object["status"].(map[string]any)
	currentHealthy := intOf(status["currentHealthy"])
	desiredHealthy := intOf(status["desiredHealthy"])
	health := fmt.Sprintf("%d/%d", currentHealthy, desiredHealthy)
	state := "Healthy"
	if desiredHealthy > 0 && currentHealthy < desiredHealthy {
		state = "Disrupted"
	}
	if conditions, ok := status["conditions"].([]any); ok {
		for _, raw := range conditions {
			condition, _ := raw.(map[string]any)
			if fieldText(condition, "type", "") == "DisruptionAllowed" && fieldText(condition, "status", "") == "False" {
				if state == "Healthy" {
					state = "NoEvictions"
				}
				break
			}
		}
	}
	return map[string]any{
		"status":             state,
		"minAvailable":       fieldText(spec, "minAvailable", "-"),
		"maxUnavailable":     fieldText(spec, "maxUnavailable", "-"),
		"selector":           compactMapText(spec["selector"]),
		"currentHealthy":     health,
		"disruptionsAllowed": intOf(status["disruptionsAllowed"]),
		"expectedPods":       intOf(status["expectedPods"]),
	}
}

func limitRangeSummary(object map[string]any, _ string) map[string]any {
	spec, _ := object["spec"].(map[string]any)
	items, _ := spec["limits"].([]any)
	types := make([]string, 0, len(items))
	defaults := make([]string, 0, len(items))
	requests := make([]string, 0, len(items))
	mins := make([]string, 0, len(items))
	maxs := make([]string, 0, len(items))
	seenType := map[string]bool{}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		itemType := fieldText(item, "type", "")
		if itemType != "" && !seenType[itemType] {
			seenType[itemType] = true
			types = append(types, itemType)
		}
		appendNonEmpty(&defaults, resourceListText(item["default"]))
		appendNonEmpty(&requests, resourceListText(item["defaultRequest"]))
		appendNonEmpty(&mins, resourceListText(item["min"]))
		appendNonEmpty(&maxs, resourceListText(item["max"]))
	}
	return map[string]any{
		"types":          strings.Join(types, ", "),
		"itemCount":      len(items),
		"default":        strings.Join(defaults, "; "),
		"defaultRequest": strings.Join(requests, "; "),
		"min":            strings.Join(mins, "; "),
		"max":            strings.Join(maxs, "; "),
	}
}

func resourceQuotaSummary(object map[string]any, _ string) map[string]any {
	spec, _ := object["spec"].(map[string]any)
	status, _ := object["status"].(map[string]any)
	hard, _ := spec["hard"].(map[string]any)
	used, _ := status["used"].(map[string]any)
	exceeded := false
	keys := map[string]bool{}
	for key := range hard {
		keys[key] = true
	}
	for key := range used {
		keys[key] = true
	}
	sortedKeys := make([]string, 0, len(keys))
	for key := range keys {
		sortedKeys = append(sortedKeys, key)
	}
	sort.Strings(sortedKeys)
	parts := make([]string, 0, len(sortedKeys))
	for _, key := range sortedKeys {
		hardText := fieldText(hard, key, "-")
		usedText := fieldText(used, key, "0")
		parts = append(parts, key+"="+usedText+"/"+hardText)
		if hardText == "-" || usedText == "0" {
			continue
		}
		hardQuantity, hardErr := resource.ParseQuantity(hardText)
		usedQuantity, usedErr := resource.ParseQuantity(usedText)
		if hardErr == nil && usedErr == nil && usedQuantity.Cmp(hardQuantity) > 0 {
			exceeded = true
		}
	}
	state := "Active"
	if exceeded {
		state = "Exceeded"
	}
	scopes := []string{}
	if rawScopes, ok := spec["scopes"].([]any); ok {
		for _, scope := range rawScopes {
			scopes = append(scopes, fmt.Sprint(scope))
		}
	}
	return map[string]any{
		"status":     state,
		"hard":       resourceListText(hard),
		"used":       resourceListText(used),
		"usage":      strings.Join(parts, ", "),
		"scopes":     strings.Join(scopes, ", "),
		"scopeCount": len(scopes),
	}
}

func resourceListText(value any) string {
	values := map[string]any{}
	switch typed := value.(type) {
	case map[string]any:
		values = typed
	case map[string]string:
		for key, item := range typed {
			values[key] = item
		}
	default:
		return ""
	}
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+fmt.Sprint(values[key]))
	}
	return strings.Join(parts, ", ")
}

func compactMapText(value any) string {
	text := resourceListText(value)
	if text == "" {
		return "-"
	}
	return text
}

func appendNonEmpty(items *[]string, value string) {
	if strings.TrimSpace(value) != "" {
		*items = append(*items, value)
	}
}
