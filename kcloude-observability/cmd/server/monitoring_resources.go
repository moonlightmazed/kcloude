package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

const (
	monitoringCoreGroup              = "monitoring.coreos.com"
	monitoringPrometheusRuleKind     = "PrometheusRule"
	monitoringServiceMonitorKind     = "ServiceMonitor"
	monitoringPodMonitorKind         = "PodMonitor"
	monitoringAlertmanagerConfigKind = "AlertmanagerConfig"
	monitoringManagedLabel           = "kcloude.io/managed"
)

var (
	gvrPrometheusRules     = schema.GroupVersionResource{Group: monitoringCoreGroup, Version: "v1", Resource: "prometheusrules"}
	gvrServiceMonitors     = schema.GroupVersionResource{Group: monitoringCoreGroup, Version: "v1", Resource: "servicemonitors"}
	gvrPodMonitors         = schema.GroupVersionResource{Group: monitoringCoreGroup, Version: "v1", Resource: "podmonitors"}
	gvrAlertmanagerConfigs = schema.GroupVersionResource{Group: monitoringCoreGroup, Version: "v1alpha1", Resource: "alertmanagerconfigs"}
)

func registerMonitoringResourceRoutes(h *server.Hertz) {
	configs := []kubeclient.LiveResourceConfig{
		{
			Module:     "observability",
			Resource:   "prometheus-rules",
			GVR:        gvrPrometheusRules,
			Kind:       monitoringPrometheusRuleKind,
			Namespaced: true,
			WriteGuard: func(desired, _ *unstructured.Unstructured, _ string) error {
				return validateMonitoringRuleRequest(desired)
			},
		},
		{
			Module:     "observability",
			Resource:   "service-monitors",
			GVR:        gvrServiceMonitors,
			Kind:       monitoringServiceMonitorKind,
			Namespaced: true,
			WriteGuard: func(desired, _ *unstructured.Unstructured, _ string) error {
				return validateMonitoringRuleRequest(desired)
			},
		},
		{
			Module:     "observability",
			Resource:   "pod-monitors",
			GVR:        gvrPodMonitors,
			Kind:       monitoringPodMonitorKind,
			Namespaced: true,
			WriteGuard: func(desired, _ *unstructured.Unstructured, _ string) error {
				return validateMonitoringRuleRequest(desired)
			},
		},
		{
			Module:     "observability",
			Resource:   "alertmanager-configs",
			GVR:        gvrAlertmanagerConfigs,
			Kind:       monitoringAlertmanagerConfigKind,
			Namespaced: true,
			WriteGuard: func(desired, _ *unstructured.Unstructured, _ string) error {
				return validateMonitoringRuleRequest(desired)
			},
		},
	}
	for _, cfg := range configs {
		kubeclient.RegisterLiveResource(h, cfg)
	}
}

func validateMonitoringRuleRequest(object *unstructured.Unstructured) error {
	if object == nil {
		return fmt.Errorf("监控制度资源对象不能为空")
	}
	spec, _ := object.Object["spec"].(map[string]any)
	if spec == nil {
		return fmt.Errorf("资源缺少 spec")
	}
	switch strings.TrimSpace(object.GetKind()) {
	case monitoringPrometheusRuleKind:
		groups, _ := spec["groups"].([]any)
		if len(groups) == 0 {
			return fmt.Errorf("PrometheusRule 至少需要一个 group")
		}
		for i, rawGroup := range groups {
			group, ok := rawGroup.(map[string]any)
			if !ok {
				return fmt.Errorf("PrometheusRule group[%d] 必须是对象", i)
			}
			if groupString(group, "name") == "" {
				return fmt.Errorf("PrometheusRule group[%d] 缺少 name", i)
			}
			rules, _ := group["rules"].([]any)
			if len(rules) == 0 {
				return fmt.Errorf("PrometheusRule group[%d] 至少需要一条规则", i)
			}
			for j, rawRule := range rules {
				rule, ok := rawRule.(map[string]any)
				if !ok {
					return fmt.Errorf("PrometheusRule group[%d] rule[%d] 必须是对象", i, j)
				}
				if groupString(rule, "expr") == "" {
					return fmt.Errorf("PrometheusRule group[%d] rule[%d] 缺少 expr", i, j)
				}
				if groupString(rule, "alert") == "" && groupString(rule, "record") == "" {
					return fmt.Errorf("PrometheusRule group[%d] rule[%d] 至少需要 alert 或 record", i, j)
				}
			}
		}
	case monitoringServiceMonitorKind:
		if !monitoringSelectorNonEmpty(spec["selector"]) {
			return fmt.Errorf("ServiceMonitor 必须提供非空 selector")
		}
		endpoints, _ := spec["endpoints"].([]any)
		if len(endpoints) == 0 {
			return fmt.Errorf("ServiceMonitor 至少需要一个 endpoint")
		}
	case monitoringPodMonitorKind:
		if !monitoringSelectorNonEmpty(spec["selector"]) {
			return fmt.Errorf("PodMonitor 必须提供非空 selector")
		}
		endpoints, _ := spec["podMetricsEndpoints"].([]any)
		if len(endpoints) == 0 {
			return fmt.Errorf("PodMonitor 至少需要一个 podMetricsEndpoint")
		}
	case monitoringAlertmanagerConfigKind:
		receivers, _ := spec["receivers"].([]any)
		if len(receivers) == 0 {
			return fmt.Errorf("AlertmanagerConfig 至少需要一个 receiver")
		}
		for i, rawReceiver := range receivers {
			receiver, ok := rawReceiver.(map[string]any)
			if !ok {
				return fmt.Errorf("AlertmanagerConfig receiver[%d] 必须是对象", i)
			}
			if groupString(receiver, "name") == "" {
				return fmt.Errorf("AlertmanagerConfig receiver[%d] 缺少 name", i)
			}
		}
	default:
		return fmt.Errorf("不支持的监控 CRD 类型 %q", object.GetKind())
	}
	return nil
}

func groupString(source map[string]any, key string) string {
	value, ok := source[key]
	if !ok || value == nil {
		return ""
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "<nil>" {
		return ""
	}
	return text
}

func monitoringSelectorNonEmpty(value any) bool {
	selector, ok := value.(map[string]any)
	if !ok || len(selector) == 0 {
		return false
	}
	for _, key := range []string{"matchLabels", "matchExpressions"} {
		switch typed := selector[key].(type) {
		case map[string]any:
			if len(typed) > 0 {
				return true
			}
		case []any:
			if len(typed) > 0 {
				return true
			}
		}
	}
	return false
}

func alertRuleToPrometheusRule(rule map[string]any) (*unstructured.Unstructured, error) {
	name := strings.TrimSpace(textOr(rule["name"], ""))
	cluster := strings.TrimSpace(textOr(rule["cluster"], ""))
	expr := strings.TrimSpace(textOr(rule["expr"], ""))
	if name == "" {
		return nil, fmt.Errorf("告警规则缺少 name")
	}
	if expr == "" {
		return nil, fmt.Errorf("告警规则缺少 PromQL 表达式")
	}
	clusterLabel := prometheusClusterLabel()
	if cluster != "" && cluster != "全局" && !expressionHasClusterMatcher(expr, clusterLabel, cluster) {
		return nil, fmt.Errorf("集群规则表达式必须显式包含 %s=%q 标签匹配，才能安全同步到 PrometheusRule", clusterLabel, cluster)
	}
	hash := sha1.Sum([]byte(cluster + "/" + name))
	digest := hex.EncodeToString(hash[:])
	resourceName := "kcloude-" + digest
	ruleLabels := map[string]any{
		"severity":     textOr(rule["severity"], "警告"),
		"kcloude_rule": name,
	}
	if namespace := strings.TrimSpace(textOr(rule["namespace"], "")); namespace != "" {
		ruleLabels["namespace"] = namespace
	}
	if cluster != "" && cluster != "全局" {
		ruleLabels["cluster"] = cluster
	}
	generatedRule := map[string]any{
		"alert":  name,
		"expr":   expr,
		"labels": ruleLabels,
		"annotations": map[string]any{
			"summary": "Kcloude 告警: " + name,
		},
	}
	if channel := strings.TrimSpace(textOr(rule["channel"], "")); channel != "" {
		generatedRule["annotations"].(map[string]any)["channel"] = channel
	}
	if duration := parseAlertFor(textOr(rule["for"], "")); duration > 0 {
		generatedRule["for"] = formatPrometheusDuration(duration)
	} else {
		generatedRule["for"] = "0s"
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": monitoringCoreGroup + "/v1",
		"kind":       monitoringPrometheusRuleKind,
		"metadata": map[string]any{
			"name":      resourceName,
			"namespace": monitoringNamespace,
			"labels": map[string]any{
				monitoringManagedLabel:  "true",
				"kcloude.io/alert-rule": digest,
			},
		},
		"spec": map[string]any{
			"groups": []any{
				map[string]any{
					"name":  "kcloude-" + digest[:12],
					"rules": []any{generatedRule},
				},
			},
		},
	}}, nil
}

func expressionHasClusterMatcher(expr, label, cluster string) bool {
	compact := strings.NewReplacer(" ", "", "\t", "", "\n", "", "\r", "").Replace(expr)
	quotedCluster := strconv.Quote(cluster)
	return strings.Contains(compact, label+"="+quotedCluster) ||
		strings.Contains(compact, label+"=~"+quotedCluster)
}

func formatPrometheusDuration(duration time.Duration) string {
	if duration <= 0 {
		return "0s"
	}
	parts := make([]string, 0, 3)
	if hours := duration / time.Hour; hours > 0 {
		parts = append(parts, strconv.FormatInt(int64(hours), 10)+"h")
		duration -= hours * time.Hour
	}
	if minutes := duration / time.Minute; minutes > 0 {
		parts = append(parts, strconv.FormatInt(int64(minutes), 10)+"m")
		duration -= minutes * time.Minute
	}
	if seconds := duration / time.Second; seconds > 0 {
		parts = append(parts, strconv.FormatInt(int64(seconds), 10)+"s")
		duration -= seconds * time.Second
	}
	if len(parts) == 0 {
		return duration.String()
	}
	if duration > 0 {
		parts = append(parts, duration.String())
	}
	return strings.Join(parts, "")
}

func syncAlertRuleToKubernetes(ctx context.Context, clients *kubeclient.Clients, rule map[string]any) (map[string]any, error) {
	if clients == nil || clients.Dynamic == nil {
		return nil, fmt.Errorf("Kubernetes dynamic 客户端不可用")
	}
	available, err := monitoringResourceAvailable(ctx, clients, monitoringCoreGroup+"/v1", "prometheusrules")
	if err != nil {
		return nil, err
	}
	if !available {
		return nil, fmt.Errorf("Monitoring PrometheusRule CRD 未安装")
	}
	desired, err := alertRuleToPrometheusRule(rule)
	if err != nil {
		return nil, err
	}
	resource := clients.Dynamic.Resource(gvrPrometheusRules).Namespace(desired.GetNamespace())
	existing, err := resource.Get(ctx, desired.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		created, createErr := resource.Create(ctx, desired, metav1.CreateOptions{})
		if createErr != nil {
			return nil, fmt.Errorf("创建 PrometheusRule 失败: %w", createErr)
		}
		return syncResultFromObject(created), nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 PrometheusRule 失败: %w", err)
	}
	if existing.GetLabels()[monitoringManagedLabel] != "true" {
		return nil, fmt.Errorf("同名 PrometheusRule %s 不是由 Kcloude 管理，拒绝覆盖", desired.GetName())
	}
	desired.SetResourceVersion(existing.GetResourceVersion())
	updated, err := resource.Update(ctx, desired, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("更新 PrometheusRule 失败: %w", err)
	}
	return syncResultFromObject(updated), nil
}

func deleteAlertRuleFromKubernetes(ctx context.Context, clients *kubeclient.Clients, rule map[string]any) error {
	if clients == nil || clients.Dynamic == nil {
		return fmt.Errorf("Kubernetes dynamic 客户端不可用")
	}
	available, err := monitoringResourceAvailable(ctx, clients, monitoringCoreGroup+"/v1", "prometheusrules")
	if err != nil {
		return err
	}
	if !available {
		return nil
	}
	desired, err := alertRuleToPrometheusRule(rule)
	if err != nil {
		return err
	}
	resource := clients.Dynamic.Resource(gvrPrometheusRules).Namespace(desired.GetNamespace())
	existing, err := resource.Get(ctx, desired.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取 PrometheusRule 失败: %w", err)
	}
	if existing.GetLabels()[monitoringManagedLabel] != "true" {
		return fmt.Errorf("同名 PrometheusRule %s 不是由 Kcloude 管理，拒绝删除", desired.GetName())
	}
	if err := resource.Delete(ctx, desired.GetName(), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 PrometheusRule 失败: %w", err)
	}
	return nil
}

func monitoringResourceAvailable(ctx context.Context, clients *kubeclient.Clients, groupVersion, resourceName string) (bool, error) {
	if clients == nil || clients.Kube == nil {
		return false, fmt.Errorf("Kubernetes 客户端不可用")
	}
	list, err := clients.Kube.Discovery().ServerResourcesForGroupVersion(groupVersion)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	for _, resource := range list.APIResources {
		if resource.Name == resourceName {
			return true, nil
		}
	}
	return false, nil
}

func syncResultFromObject(object *unstructured.Unstructured) map[string]any {
	return map[string]any{
		"kind":            object.GetKind(),
		"name":            object.GetName(),
		"namespace":       object.GetNamespace(),
		"resourceVersion": object.GetResourceVersion(),
		"status":          "Synced",
	}
}

func alertRuleSyncAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	cluster := strings.TrimSpace(textOr(a.Current["cluster"], ""))
	if cluster == "" || cluster == "全局" {
		return nil, fmt.Errorf("同步到 Prometheus 需要指定具体集群")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	synced, err := syncAlertRuleToKubernetes(ctx, clients, a.Current)
	if err != nil {
		return nil, err
	}
	a.Current["engine"] = "prometheus"
	a.Current["prometheusRuleName"] = synced["name"]
	a.Current["prometheusNamespace"] = synced["namespace"]
	a.Current["syncedAt"] = crud.Now()
	a.Current["prometheusStatus"] = "Synced"
	return a.Save(ctx)
}

func alertRuleUnsyncAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	cluster := strings.TrimSpace(textOr(a.Current["cluster"], ""))
	if cluster != "" && cluster != "全局" {
		clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
		if err != nil {
			return nil, err
		}
		if err := deleteAlertRuleFromKubernetes(ctx, clients, a.Current); err != nil {
			return nil, err
		}
	}
	a.Current["engine"] = "kcloude"
	delete(a.Current, "prometheusRuleName")
	delete(a.Current, "prometheusNamespace")
	delete(a.Current, "syncedAt")
	a.Current["prometheusStatus"] = "NotSynced"
	return a.Save(ctx)
}

func shouldSkipLocalAlertEvaluation(data map[string]any) bool {
	return strings.EqualFold(textOr(data["engine"], ""), "prometheus") ||
		strings.TrimSpace(textOr(data["prometheusRuleName"], "")) != ""
}

func prepareLocalAlertRuleCreate(body map[string]any) {
	body["engine"] = "kcloude"
	body["prometheusStatus"] = "NotSynced"
	delete(body, "prometheusRuleName")
	delete(body, "prometheusNamespace")
	delete(body, "syncedAt")
}

func prepareLocalAlertRuleUpdate(current, body map[string]any) {
	for _, key := range []string{"engine", "prometheusRuleName", "prometheusNamespace", "syncedAt", "prometheusStatus"} {
		if value, ok := current[key]; ok {
			body[key] = value
		} else {
			delete(body, key)
		}
	}
}

func syncUpdatedPrometheusAlertRule(ctx context.Context, current, body map[string]any) error {
	if !strings.EqualFold(textOr(current["engine"], ""), "prometheus") {
		return nil
	}
	merged := map[string]any{}
	for key, value := range current {
		merged[key] = value
	}
	for key, value := range body {
		merged[key] = value
	}
	cluster := strings.TrimSpace(textOr(merged["cluster"], ""))
	if cluster == "" || cluster == "全局" {
		return fmt.Errorf("已同步的告警规则必须保留具体集群")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if _, err := syncAlertRuleToKubernetes(ctx, clients, merged); err != nil {
		return err
	}
	body["syncedAt"] = crud.Now()
	return nil
}

func deleteSyncedPrometheusAlertRule(ctx context.Context, current map[string]any) error {
	if !strings.EqualFold(textOr(current["engine"], ""), "prometheus") {
		return nil
	}
	cluster := strings.TrimSpace(textOr(current["cluster"], ""))
	if cluster == "" || cluster == "全局" {
		return fmt.Errorf("已同步的告警规则缺少具体集群")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	return deleteAlertRuleFromKubernetes(ctx, clients, current)
}
