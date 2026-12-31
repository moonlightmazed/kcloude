package main

import (
	"context"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestNormalizeContainerLimit(t *testing.T) {
	requests, limits, err := normalizeContainerLimit(map[string]any{
		"requestsCpu":    "100m",
		"requestsMemory": "128Mi",
		"limitsCpu":      "500m",
		"limitsMemory":   "512Mi",
	})
	if err != nil {
		t.Fatalf("normalizeContainerLimit failed: %v", err)
	}
	if requests.Cpu().String() != "100m" || requests.Memory().String() != "128Mi" {
		t.Fatalf("requests = cpu:%s mem:%s", requests.Cpu().String(), requests.Memory().String())
	}
	if limits.Cpu().String() != "500m" || limits.Memory().String() != "512Mi" {
		t.Fatalf("limits = cpu:%s mem:%s", limits.Cpu().String(), limits.Memory().String())
	}
	if _, _, err := normalizeContainerLimit(map[string]any{"unknown": "1"}); err == nil {
		t.Fatal("未知 containerDefault 字段应被拒绝")
	}
}

func TestNormalizeProjectQuotaOptionalFields(t *testing.T) {
	namespaceBody := map[string]any{"scope": "namespace", "namespaceDefaultHard": "", "containerDefault": ""}
	if err := normalizeProjectQuotaOptionalFields(namespaceBody); err != nil {
		t.Fatalf("空的可选字段不应阻止 namespace 配额创建: %v", err)
	}
	if _, ok := namespaceBody["namespaceDefaultHard"]; ok {
		t.Fatal("空可选字段应被清理")
	}
	if err := normalizeProjectQuotaOptionalFields(map[string]any{
		"scope": "namespace", "namespaceDefaultHard": `{"cpu":"1"}`,
	}); err == nil {
		t.Fatal("namespace scope 不应接受 Project 默认配额")
	}
	projectBody := map[string]any{
		"scope":                "project",
		"namespaceDefaultHard": `{"cpu":"1","memory":"2Gi"}`,
		"containerDefault":     `{"requestsCpu":"100m","limitsCpu":"500m"}`,
	}
	if err := normalizeProjectQuotaOptionalFields(projectBody); err != nil {
		t.Fatalf("project 可选配额解析失败: %v", err)
	}
	if projectBody["namespaceDefaultHard"] == nil || projectBody["containerDefault"] == nil {
		t.Fatal("project 可选配额应解析为对象")
	}
}

func TestSystemNamespacesOrDefaultMatchesRancherDefaults(t *testing.T) {
	defaults := systemNamespacesOrDefault("")
	for _, name := range []string{"kube-system", "kube-public", "kube-node-lease", "cattle-system", "cattle-fleet-system", "calico-system"} {
		if !containsString(defaults, name) {
			t.Fatalf("默认系统命名空间缺少 %q: %v", name, defaults)
		}
	}
	if len(defaults) != 22 {
		t.Fatalf("默认系统命名空间数量 = %d, want 22 (Rancher v2.11.0)", len(defaults))
	}
	if containsString(defaults, "default") {
		t.Fatal("default 命名空间应归 Default Project，而不是 System Project")
	}

	got := systemNamespacesOrDefault(" kube-system, custom-system ,, kube-public ")
	want := []string{"kube-system", "custom-system", "kube-public"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("自定义系统命名空间 = %v, want %v", got, want)
	}
}

func TestInitialProjectNamespaceMapping(t *testing.T) {
	systemNamespaces := []string{"kube-system", "cattle-system"}
	cases := map[string]string{
		"default":       "default",
		"kube-system":   "system",
		"cattle-system": "system",
		"team-dev":      "",
	}
	for namespace, want := range cases {
		if got := initialProjectCodeForNamespace(namespace, systemNamespaces); got != want {
			t.Fatalf("initialProjectCodeForNamespace(%q) = %q, want %q", namespace, got, want)
		}
	}
}

func TestValidateProjectNamespaceMoveRejectsQuotaAndClusterMismatch(t *testing.T) {
	source := map[string]any{
		"cluster":   "cluster-a",
		"namespace": "team-dev",
		"projectId": uint64(11),
	}
	if err := validateProjectNamespaceMove(source, map[string]any{
		"cluster":       "cluster-a",
		"displayName":   "Quota Target",
		"resourceQuota": map[string]any{"limit": map[string]any{"cpu": "4"}},
	}, 22); err == nil || !strings.Contains(err.Error(), "资源配额") {
		t.Fatalf("移动到已设置 ResourceQuota 的 Project 应被拒绝，got %v", err)
	}
	if err := validateProjectNamespaceMove(source, map[string]any{
		"cluster": "cluster-b",
	}, 22); err == nil || !strings.Contains(err.Error(), "所属集群") {
		t.Fatalf("跨集群移动应被拒绝，got %v", err)
	}
	if err := validateProjectNamespaceMove(source, map[string]any{
		"cluster": "cluster-a",
	}, 22); err != nil {
		t.Fatalf("无配额且同集群的移动应允许: %v", err)
	}
	if err := validateProjectNamespaceMove(source, nil, 0); err != nil {
		t.Fatalf("解除 Project 归属应允许: %v", err)
	}
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func TestTenantClusterListTreatsDashAsNoClusters(t *testing.T) {
	got, err := tenantClusterList(context.Background(), "-")
	if err != nil {
		t.Fatalf("tenantClusterList(-) failed: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("tenantClusterList(-) = %v, want empty", got)
	}
}

func TestRemoveClusterFromTenantClusters(t *testing.T) {
	cases := []struct {
		name        string
		raw         any
		wantValue   any
		wantChanged bool
	}{
		{"从字符串列表移除", "cluster-a,cluster-b", "cluster-b", true},
		{"移除最后一个集群", "cluster-a", "-", true},
		{"从数组移除", []any{"cluster-a", "cluster-b"}, "cluster-b", true},
		{"不包含目标集群", "cluster-b,cluster-c", "cluster-b,cluster-c", false},
		{"全部集群动态范围不修改", "全部", "全部", false},
		{"无集群占位保持不变", "-", "-", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := removeClusterFromTenantClusters(tc.raw, "cluster-a")
			if changed != tc.wantChanged || !reflect.DeepEqual(got, tc.wantValue) {
				t.Fatalf("removeClusterFromTenantClusters(%v) = (%v, %v), want (%v, %v)",
					tc.raw, got, changed, tc.wantValue, tc.wantChanged)
			}
		})
	}
}

func TestApplyProjectTotalQuotaMetadataTracksChanges(t *testing.T) {
	project := map[string]any{}
	quota := map[string]any{
		"namespaceDefaultHard": map[string]any{"cpu": "1", "memory": "2Gi"},
		"containerDefault":     map[string]any{"requestsCpu": "100m"},
	}
	hard := corev1.ResourceList{
		corev1.ResourceRequestsCPU:    resource.MustParse("4"),
		corev1.ResourceRequestsMemory: resource.MustParse("8Gi"),
	}
	changed, err := applyProjectTotalQuotaMetadata(project, quota, hard)
	if err != nil {
		t.Fatalf("apply quota metadata: %v", err)
	}
	if !changed || project["resourceQuota"] == nil || project["namespaceDefaultResourceQuota"] == nil || project["containerDefaultResourceLimit"] == nil {
		t.Fatalf("quota metadata not applied: %v", project)
	}
	changed, err = applyProjectTotalQuotaMetadata(project, quota, hard)
	if err != nil || changed {
		t.Fatalf("unchanged metadata should not rewrite: changed=%v err=%v", changed, err)
	}
	changed, err = applyProjectTotalQuotaMetadata(project, nil, nil)
	if err != nil || !changed {
		t.Fatalf("remove metadata: changed=%v err=%v", changed, err)
	}
	for _, key := range []string{"resourceQuota", "namespaceDefaultResourceQuota", "containerDefaultResourceLimit"} {
		if _, exists := project[key]; exists {
			t.Fatalf("%s should be removed: %v", key, project)
		}
	}
}
