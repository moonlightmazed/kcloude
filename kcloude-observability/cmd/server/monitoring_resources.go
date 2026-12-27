package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app/server"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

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
			Module:              "observability",
			Resource:            "prometheus-rules",
			NotInstalledMessage: "Monitoring 组件未安装，无法管理该类资源",
			GVR:                 gvrPrometheusRules,
			Kind:                monitoringPrometheusRuleKind,
			Namespaced:          true,
			// 集群级规则与 ClusterFlow 一样要落在组件命名空间，Rancher 允许集群所有者在这些命名空间写。
			ProtectedNamespaceWritable: true,
			WriteGuard:                 monitoringRuleWriteGuard,
		},
		{
			Module:              "observability",
			Resource:            "service-monitors",
			NotInstalledMessage: "Monitoring 组件未安装，无法管理该类资源",
			GVR:                 gvrServiceMonitors,
			Kind:                monitoringServiceMonitorKind,
			Namespaced:          true,
			// 集群级规则与 ClusterFlow 一样要落在组件命名空间，Rancher 允许集群所有者在这些命名空间写。
			ProtectedNamespaceWritable: true,
			WriteGuard:                 monitoringRuleWriteGuard,
		},
		{
			Module:              "observability",
			Resource:            "pod-monitors",
			NotInstalledMessage: "Monitoring 组件未安装，无法管理该类资源",
			GVR:                 gvrPodMonitors,
			Kind:                monitoringPodMonitorKind,
			Namespaced:          true,
			// 集群级规则与 ClusterFlow 一样要落在组件命名空间，Rancher 允许集群所有者在这些命名空间写。
			ProtectedNamespaceWritable: true,
			WriteGuard:                 monitoringRuleWriteGuard,
		},
		{
			Module:              "observability",
			Resource:            "alertmanager-configs",
			NotInstalledMessage: "Monitoring 组件未安装，无法管理该类资源",
			GVR:                 gvrAlertmanagerConfigs,
			Kind:                monitoringAlertmanagerConfigKind,
			Namespaced:          true,
			// 集群级规则与 ClusterFlow 一样要落在组件命名空间，Rancher 允许集群所有者在这些命名空间写。
			ProtectedNamespaceWritable: true,
			WriteGuard:                 monitoringRuleWriteGuard,
		},
	}
	for _, cfg := range configs {
		kubeclient.RegisterLiveResource(h, cfg)
	}
}

// monitoringRuleWriteGuard 只校验写入内容。删除时没有期望对象，不经过内容校验，
// 权限由网关 RBAC 与集群 API Server 判定。
func monitoringRuleWriteGuard(desired, _ *unstructured.Unstructured, verb string) error {
	if verb == "delete" {
		return nil
	}
	return validateMonitoringRuleRequest(desired)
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
