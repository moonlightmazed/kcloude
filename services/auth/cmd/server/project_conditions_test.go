package main

import (
	"encoding/json"
	"testing"
)

func TestUpsertProjectConditionsTracksStatusTransitions(t *testing.T) {
	project := map[string]any{}
	if !upsertProjectConditions(project, []projectConditionValue{{
		Type:    projectConditionDefaultNamespaces,
		Status:  "True",
		Reason:  "Assigned",
		Message: "default namespace assigned",
	}}, "2026-01-01 00:00:00") {
		t.Fatal("首次设置条件应返回 changed=true")
	}
	if got := projectConditionStatus(project, projectConditionDefaultNamespaces); got != "True" {
		t.Fatalf("condition status = %q, want True", got)
	}
	raw, _ := json.Marshal(project)
	decoded := map[string]any{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal project: %v", err)
	}
	if upsertProjectConditions(decoded, []projectConditionValue{{
		Type:    projectConditionDefaultNamespaces,
		Status:  "True",
		Reason:  "Assigned",
		Message: "default namespace assigned",
	}}, "2026-01-01 00:01:00") {
		t.Fatal("相同状态、原因和消息不应重复改写条件时间")
	}
	conditions := decoded["conditions"].([]any)
	first := conditions[0].(map[string]any)
	if first["lastUpdateTime"] != "2026-01-01 00:00:00" {
		t.Fatalf("未变化条件时间被覆盖: %v", first)
	}
	if !upsertProjectConditions(decoded, []projectConditionValue{{
		Type:    projectConditionDefaultNamespaces,
		Status:  "False",
		Reason:  "AssignmentFailed",
		Message: "cluster unavailable",
	}}, "2026-01-01 00:02:00") {
		t.Fatal("状态跃迁应返回 changed=true")
	}
	conditions = decoded["conditions"].([]any)
	first = conditions[0].(map[string]any)
	if first["status"] != "False" || first["lastUpdateTime"] != "2026-01-01 00:02:00" || first["lastTransitionTime"] != "2026-01-01 00:02:00" {
		t.Fatalf("状态跃迁字段错误: %v", first)
	}
}

func TestUpsertProjectConditionsMergesIndependentTypes(t *testing.T) {
	project := map[string]any{}
	upsertProjectConditions(project, []projectConditionValue{
		{Type: projectConditionCreatorMadeOwner, Status: "True", Reason: "OwnerBound"},
		{Type: projectConditionInitialRolesPopulated, Status: "True", Reason: "RolesSynced"},
	}, "2026-01-01 00:00:00")
	if got := projectConditionStatus(project, projectConditionCreatorMadeOwner); got != "True" {
		t.Fatalf("CreatorMadeOwner = %q", got)
	}
	if got := projectConditionStatus(project, projectConditionInitialRolesPopulated); got != "True" {
		t.Fatalf("InitialRolesPopulated = %q", got)
	}
	conditions := project["conditions"].([]any)
	if len(conditions) != 2 {
		t.Fatalf("conditions length = %d, want 2", len(conditions))
	}
}
