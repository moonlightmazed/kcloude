package crud

import (
	"errors"
	"testing"
)

func TestNewRegistryPreservesExplicitIdentityFields(t *testing.T) {
	reg := NewRegistry("security", nil, nil, []*Resource{
		{Name: "projects", IdentityFields: []string{"cluster", "name"}},
		{Name: "users"},
	})
	if got := reg.resources["projects"].IdentityFields; len(got) != 2 || got[0] != "cluster" || got[1] != "name" {
		t.Fatalf("显式 IdentityFields 被覆盖: %v", got)
	}
	if got := reg.resources["users"].IdentityFields; len(got) != 1 || got[0] != "username" {
		t.Fatalf("默认身份字段未生效: %v", got)
	}
}

func TestResourceNamespaced(t *testing.T) {
	if !resourceNamespaced(&Resource{Name: "deployments", ClusterScoped: true}) {
		t.Fatal("deployments 应按 namespace 过滤")
	}
	if !resourceNamespaced(&Resource{Name: "custom", ClusterScoped: true, Filter: []string{"namespace"}}) {
		t.Fatal("声明 namespace filter 的资源应按 namespace 过滤")
	}
	if resourceNamespaced(&Resource{Name: "nodes", ClusterScoped: true}) {
		t.Fatal("nodes 不应按 namespace 过滤")
	}
}

func TestListTimeRangeConditionsAreAppliedOnlyWhenTimeFieldDeclared(t *testing.T) {
	resource := &Resource{Name: "logs", ClusterScoped: true, Filter: []string{"namespace"}, TimeField: "time"}
	where, args := appendListTimeRangeConditions([]string{"1=1"}, []any{"team-a"}, resource, ListQuery{
		Start: "2026-01-02 00:00:00", End: "2026-01-02 23:59:59",
	})
	if len(where) != 3 || len(args) != 3 {
		t.Fatalf("where/args = %#v / %#v", where, args)
	}
	if where[1] != "JSON_UNQUOTE(JSON_EXTRACT(data, '$.time')) >= ?" ||
		where[2] != "JSON_UNQUOTE(JSON_EXTRACT(data, '$.time')) <= ?" {
		t.Fatalf("time conditions = %#v", where)
	}
	withoutTime := &Resource{Name: "pods", ClusterScoped: true}
	where, args = appendListTimeRangeConditions([]string{"1=1"}, nil, withoutTime, ListQuery{Start: "a", End: "b"})
	if len(where) != 1 || len(args) != 0 {
		t.Fatalf("resource without TimeField changed query: %#v %#v", where, args)
	}
	left := listCacheKey("logs", 1, ListQuery{Start: "a"}, "")
	right := listCacheKey("logs", 1, ListQuery{Start: "b"}, "")
	if left == right {
		t.Fatal("list cache key must include time range")
	}
}

func TestExternalListFallbackMarker(t *testing.T) {
	if got := externalListFallback(errors.New("es unavailable")); got != "mysql" {
		t.Fatalf("fallback marker = %q, want mysql", got)
	}
	if got := externalListFallback(nil); got != "" {
		t.Fatalf("successful search fallback marker = %q", got)
	}
}
