package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	kubeclient "kcloude/kcloude-common/k8s"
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

func TestAlertRuleToPrometheusRuleUsesRealDurationLabelsAndHashedName(t *testing.T) {
	rule := map[string]any{
		"name":      "高CPU",
		"cluster":   "local",
		"namespace": "team-a",
		"expr":      `up{cluster="local"} == 1`,
		"for":       "5 分钟",
		"severity":  "严重",
		"channel":   "Webhook",
	}
	object, err := alertRuleToPrometheusRule(rule)
	if err != nil {
		t.Fatalf("convert rule: %v", err)
	}
	expectedName := "kcloude-" + sha1Hex("local/高CPU")
	if object.GetName() != expectedName || object.GetNamespace() != monitoringNamespace {
		t.Fatalf("object identity = %s/%s, want %s/%s", object.GetNamespace(), object.GetName(), monitoringNamespace, expectedName)
	}
	if object.GetKind() != "PrometheusRule" || object.GetAPIVersion() != "monitoring.coreos.com/v1" {
		t.Fatalf("object type = %s %s", object.GetAPIVersion(), object.GetKind())
	}
	if object.GetLabels()["kcloude.io/managed"] != "true" {
		t.Fatalf("metadata labels = %#v", object.GetLabels())
	}
	groups, _, _ := unstructured.NestedSlice(object.Object, "spec", "groups")
	rules := groups[0].(map[string]any)["rules"].([]any)
	generated := rules[0].(map[string]any)
	if generated["alert"] != "高CPU" || generated["expr"] != `up{cluster="local"} == 1` || generated["for"] != "5m" {
		t.Fatalf("generated rule = %#v", generated)
	}
	labels := generated["labels"].(map[string]any)
	if labels["severity"] != "严重" || labels["kcloude_rule"] != "高CPU" ||
		labels["namespace"] != "team-a" || labels["cluster"] != "local" {
		t.Fatalf("rule labels = %#v", labels)
	}
	same, _ := alertRuleToPrometheusRule(rule)
	if same.GetName() != object.GetName() {
		t.Fatalf("hashed name is not deterministic: %s != %s", same.GetName(), object.GetName())
	}
	other := map[string]any{}
	for key, value := range rule {
		other[key] = value
	}
	other["cluster"] = "other"
	other["expr"] = `up{cluster="other"} == 1`
	otherObject, err := alertRuleToPrometheusRule(other)
	if err != nil {
		t.Fatalf("other cluster rule: %v", err)
	}
	if otherObject.GetName() == object.GetName() {
		t.Fatal("same rule name in different clusters must hash differently")
	}
}

func TestAlertRuleSyncRejectsUnscopedClusterExpression(t *testing.T) {
	_, err := alertRuleToPrometheusRule(map[string]any{
		"name": "unscoped", "cluster": "local", "expr": "up", "for": "1m", "severity": "警告",
	})
	if err == nil || !strings.Contains(err.Error(), `cluster="local"`) {
		t.Fatalf("unscoped expression error = %v", err)
	}
	if _, err := alertRuleToPrometheusRule(map[string]any{
		"name": "scoped", "cluster": "local", "expr": `up{cluster="local"} == 1`,
	}); err != nil {
		t.Fatalf("scoped expression rejected: %v", err)
	}
	if _, err := alertRuleToPrometheusRule(map[string]any{
		"name": "global", "cluster": "全局", "expr": "vector(1)",
	}); err != nil {
		t.Fatalf("global expression rejected: %v", err)
	}
}

func TestSyncAlertRuleCreatesAndUpdatesRealPrometheusRule(t *testing.T) {
	clients := monitoringTestClients()
	ctx := context.Background()
	rule := map[string]any{
		"name": "sync-test", "cluster": "local", "namespace": "team-a",
		"expr": `up{cluster="local"} == 1`, "for": "2m", "severity": "警告",
	}
	result, err := syncAlertRuleToKubernetes(ctx, clients, rule)
	if err != nil {
		t.Fatalf("create sync: %v", err)
	}
	name := result["name"].(string)
	created, err := clients.Dynamic.Resource(gvrPrometheusRules).Namespace(monitoringNamespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get created rule: %v", err)
	}
	if created.GetLabels()["kcloude.io/managed"] != "true" {
		t.Fatalf("created managed label = %#v", created.GetLabels())
	}
	created.SetResourceVersion("7")
	if _, err := clients.Dynamic.Resource(gvrPrometheusRules).Namespace(monitoringNamespace).Update(ctx, created, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("seed resourceVersion: %v", err)
	}
	rule["expr"] = `up{cluster="local"} == 2`
	if _, err := syncAlertRuleToKubernetes(ctx, clients, rule); err != nil {
		t.Fatalf("update sync: %v", err)
	}
	updated, err := clients.Dynamic.Resource(gvrPrometheusRules).Namespace(monitoringNamespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get updated rule: %v", err)
	}
	if updated.GetResourceVersion() != "7" {
		t.Fatalf("resourceVersion = %q, want 7", updated.GetResourceVersion())
	}
	groups, _, _ := unstructured.NestedSlice(updated.Object, "spec", "groups")
	if groups[0].(map[string]any)["rules"].([]any)[0].(map[string]any)["expr"] != `up{cluster="local"} == 2` {
		t.Fatalf("updated spec = %#v", updated.Object["spec"])
	}
	if err := deleteAlertRuleFromKubernetes(ctx, clients, rule); err != nil {
		t.Fatalf("delete rule: %v", err)
	}
	if _, err := clients.Dynamic.Resource(gvrPrometheusRules).Namespace(monitoringNamespace).Get(ctx, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("deleted rule get = %v, want NotFound", err)
	}

	foreign := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "monitoring.coreos.com/v1",
		"kind":       "PrometheusRule",
		"metadata":   map[string]any{"name": name, "namespace": monitoringNamespace},
		"spec": map[string]any{"groups": []any{map[string]any{
			"name": "foreign", "rules": []any{map[string]any{"alert": "Foreign", "expr": "vector(1)"}},
		}}},
	}}
	if _, err := clients.Dynamic.Resource(gvrPrometheusRules).Namespace(monitoringNamespace).Create(ctx, foreign, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create foreign rule: %v", err)
	}
	if _, err := syncAlertRuleToKubernetes(ctx, clients, rule); err == nil {
		t.Fatal("sync must not overwrite an unmanaged PrometheusRule")
	}
}

func TestEvaluateAlertRulesSkipsPrometheusEngineRules(t *testing.T) {
	if !shouldSkipLocalAlertEvaluation(map[string]any{"engine": "prometheus"}) {
		t.Fatal("engine=prometheus must skip local evaluation")
	}
	if !shouldSkipLocalAlertEvaluation(map[string]any{"prometheusRuleName": "kcloude-abcd"}) {
		t.Fatal("synced PrometheusRule must skip local evaluation")
	}
	if shouldSkipLocalAlertEvaluation(map[string]any{"engine": "kcloude"}) {
		t.Fatal("engine=kcloude must remain evaluated locally")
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

func monitoringTestClients() *kubeclient.Clients {
	kube := k8sfake.NewSimpleClientset()
	discoveryClient := kube.Discovery().(*fakediscovery.FakeDiscovery)
	discoveryClient.Resources = []*metav1.APIResourceList{
		{
			GroupVersion: "monitoring.coreos.com/v1",
			APIResources: []metav1.APIResource{
				{Name: "prometheusrules", Kind: "PrometheusRule"},
				{Name: "servicemonitors", Kind: "ServiceMonitor"},
				{Name: "podmonitors", Kind: "PodMonitor"},
			},
		},
		{
			GroupVersion: "monitoring.coreos.com/v1alpha1",
			APIResources: []metav1.APIResource{{Name: "alertmanagerconfigs", Kind: "AlertmanagerConfig"}},
		},
	}
	dynamicClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(),
		map[schema.GroupVersionResource]string{gvrPrometheusRules: "PrometheusRuleList"},
	)
	return &kubeclient.Clients{Kube: kube, Dynamic: dynamicClient}
}

func sha1Hex(value string) string {
	sum := sha1.Sum([]byte(value))
	return hex.EncodeToString(sum[:])
}
