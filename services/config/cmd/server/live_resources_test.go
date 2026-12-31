package main

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestProjectPolicyWriteGuardRejectsControllerManagedObjects(t *testing.T) {
	quota := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":   "project-quota",
			"labels": map[string]any{"kcloude.io/project-id": "42"},
		},
	}}
	if err := projectPolicyWriteGuard(nil, quota, "update"); err == nil {
		t.Fatal("应拒绝直接修改由 Project 配额控制器管理的 ResourceQuota")
	}
	if err := projectPolicyWriteGuard(nil, quota, "delete"); err == nil {
		t.Fatal("应拒绝直接删除由 Project 配额控制器管理的 ResourceQuota")
	}
	for _, name := range []string{"kcloude-project-42", "kcloude-container-default-42"} {
		desired := &unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{"name": name},
		}}
		if err := projectPolicyWriteGuard(desired, nil, "create"); err == nil {
			t.Fatalf("应拒绝创建保留名称 %s", name)
		}
	}
}

func TestProjectPolicyWriteGuardAllowsUserOwnedPolicies(t *testing.T) {
	custom := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "team-quota"},
	}}
	if err := projectPolicyWriteGuard(custom, nil, "create"); err != nil {
		t.Fatalf("普通用户自定义策略不应被拒绝: %v", err)
	}
	if err := projectPolicyWriteGuard(nil, custom, "delete"); err != nil {
		t.Fatalf("普通用户自定义策略不应被拒绝删除: %v", err)
	}
}

func TestPodDisruptionBudgetSummary(t *testing.T) {
	summary := podDisruptionBudgetSummary(map[string]any{
		"spec": map[string]any{"minAvailable": int64(1), "maxUnavailable": "25%"},
		"status": map[string]any{
			"currentHealthy": int64(2), "desiredHealthy": int64(2),
			"disruptionsAllowed": int64(1), "expectedPods": int64(3),
		},
	}, "")
	if summary["status"] != "Healthy" {
		t.Fatalf("status = %v, want Healthy", summary["status"])
	}
	if summary["minAvailable"] != "1" || summary["maxUnavailable"] != "25%" {
		t.Fatalf("budget = %v / %v", summary["minAvailable"], summary["maxUnavailable"])
	}
	if summary["currentHealthy"] != "2/2" || summary["disruptionsAllowed"] != 1 {
		t.Fatalf("health summary = %#v", summary)
	}
}

func TestLimitRangeSummary(t *testing.T) {
	summary := limitRangeSummary(map[string]any{
		"spec": map[string]any{
			"limits": []any{map[string]any{
				"type":           "Container",
				"default":        map[string]any{"cpu": "500m", "memory": "512Mi"},
				"defaultRequest": map[string]any{"cpu": "100m", "memory": "128Mi"},
				"min":            map[string]any{"cpu": "50m"},
				"max":            map[string]any{"cpu": "2"},
			}},
		},
	}, "")
	if summary["types"] != "Container" {
		t.Fatalf("types = %v, want Container", summary["types"])
	}
	if summary["default"] != "cpu=500m, memory=512Mi" {
		t.Fatalf("default = %v", summary["default"])
	}
	if summary["defaultRequest"] != "cpu=100m, memory=128Mi" {
		t.Fatalf("defaultRequest = %v", summary["defaultRequest"])
	}
	if summary["itemCount"] != 1 {
		t.Fatalf("itemCount = %v, want 1", summary["itemCount"])
	}
}

func TestResourceQuotaSummary(t *testing.T) {
	active := resourceQuotaSummary(map[string]any{
		"spec":   map[string]any{"hard": map[string]any{"cpu": "2", "pods": "10"}},
		"status": map[string]any{"used": map[string]any{"cpu": "1", "pods": "4"}},
	}, "")
	if active["status"] != "Active" {
		t.Fatalf("status = %v, want Active", active["status"])
	}
	if !strings.Contains(active["usage"].(string), "pods=4/10") {
		t.Fatalf("usage = %v", active["usage"])
	}

	exceeded := resourceQuotaSummary(map[string]any{
		"spec":   map[string]any{"hard": map[string]any{"cpu": "2"}},
		"status": map[string]any{"used": map[string]any{"cpu": "3"}},
	}, "")
	if exceeded["status"] != "Exceeded" {
		t.Fatalf("status = %v, want Exceeded", exceeded["status"])
	}
}
