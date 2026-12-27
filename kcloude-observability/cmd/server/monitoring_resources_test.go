package main

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestValidateMonitoringCRDs(t *testing.T) {
	validRule := monitoringObject("PrometheusRule", "valid", map[string]any{
		"groups": []any{map[string]any{
			"name":  "example",
			"rules": []any{map[string]any{"alert": "HighCPU", "expr": "vector(1)"}},
		}},
	})
	if err := validateMonitoringRuleRequest(validRule); err != nil {
		t.Fatalf("valid PrometheusRule: %v", err)
	}
	cases := []struct {
		name   string
		object *unstructured.Unstructured
	}{
		{"rule empty groups", monitoringObject("PrometheusRule", "bad", map[string]any{"groups": []any{}})},
		{"rule group no name", monitoringObject("PrometheusRule", "bad", map[string]any{"groups": []any{map[string]any{"rules": []any{map[string]any{"alert": "A", "expr": "up"}}}}})},
		{"rule missing expr", monitoringObject("PrometheusRule", "bad", map[string]any{"groups": []any{map[string]any{"name": "g", "rules": []any{map[string]any{"alert": "A"}}}}})},
		{"rule missing alert and record", monitoringObject("PrometheusRule", "bad", map[string]any{"groups": []any{map[string]any{"name": "g", "rules": []any{map[string]any{"expr": "up"}}}}})},
		{"service monitor empty selector", monitoringObject("ServiceMonitor", "bad", map[string]any{"selector": map[string]any{}, "endpoints": []any{map[string]any{"port": "web"}}})},
		{"service monitor no endpoints", monitoringObject("ServiceMonitor", "bad", map[string]any{"selector": map[string]any{"matchLabels": map[string]any{"app": "demo"}}, "endpoints": []any{}})},
		{"pod monitor no metric endpoints", monitoringObject("PodMonitor", "bad", map[string]any{"selector": map[string]any{"matchLabels": map[string]any{"app": "demo"}}, "podMetricsEndpoints": []any{}})},
		{"alertmanager config no receiver", monitoringObject("AlertmanagerConfig", "bad", map[string]any{"receivers": []any{}})},
		{"alertmanager config receiver no name", monitoringObject("AlertmanagerConfig", "bad", map[string]any{"receivers": []any{map[string]any{"webhookConfigs": []any{}}}})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateMonitoringRuleRequest(tc.object); err == nil {
				t.Fatal("expected validation failure")
			}
		})
	}
	validServiceMonitor := monitoringObject("ServiceMonitor", "valid", map[string]any{
		"selector":  map[string]any{"matchLabels": map[string]any{"app": "demo"}},
		"endpoints": []any{map[string]any{"port": "web"}},
	})
	if err := validateMonitoringRuleRequest(validServiceMonitor); err != nil {
		t.Fatalf("valid ServiceMonitor: %v", err)
	}
	validPodMonitor := monitoringObject("PodMonitor", "valid", map[string]any{
		"selector":            map[string]any{"matchLabels": map[string]any{"app": "demo"}},
		"podMetricsEndpoints": []any{map[string]any{"port": "web"}},
	})
	if err := validateMonitoringRuleRequest(validPodMonitor); err != nil {
		t.Fatalf("valid PodMonitor: %v", err)
	}
	validAlertmanager := monitoringObject("AlertmanagerConfig", "valid", map[string]any{
		"receivers": []any{map[string]any{"name": "ops", "webhookConfigs": []any{map[string]any{"url": "https://example.com/hook"}}}},
	})
	if err := validateMonitoringRuleRequest(validAlertmanager); err != nil {
		t.Fatalf("valid AlertmanagerConfig: %v", err)
	}
}

func monitoringObject(kind, name string, spec map[string]any) *unstructured.Unstructured {
	apiVersion := "monitoring.coreos.com/v1"
	if kind == "AlertmanagerConfig" {
		apiVersion = "monitoring.coreos.com/v1alpha1"
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiVersion,
		"kind":       kind,
		"metadata":   map[string]any{"name": name, "namespace": "default"},
		"spec":       spec,
	}}
}
