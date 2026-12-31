package main

import (
	"reflect"
	"testing"
)

func TestRoleNames(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want []string
	}{
		{"JSON 数组", []any{"developer", "viewer"}, []string{"developer", "viewer"}},
		{"字符串数组", []string{"developer"}, []string{"developer"}},
		{"逗号分隔字符串", "developer, viewer", []string{"developer", "viewer"}},
		{"中文逗号与分号", "发布运维，工作负载只读；viewer", []string{"发布运维", "工作负载只读", "viewer"}},
		{"去空白与空项", "  a ,, b ,  ", []string{"a", "b"}},
		{"数组里的非字符串被忽略", []any{"a", 1, nil, "b"}, []string{"a", "b"}},
		{"空值", nil, []string{}},
		{"空字符串", "", []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := roleNames(c.in)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("roleNames(%v) = %v, 期望 %v", c.in, got, c.want)
			}
		})
	}
}

func TestHasAdminRole(t *testing.T) {
	if !hasAdminRole([]any{"developer", " platform-admin "}) {
		t.Fatal("包含 platform-admin 的角色列表应被识别为管理员")
	}
	if !hasAdminRole([]string{"ADMIN"}) {
		t.Fatal("管理员角色名应不区分大小写")
	}
	if hasAdminRole([]any{"developer"}) {
		t.Fatal("普通角色不应被识别为管理员")
	}
	if hasAdminRole("platform-admin") {
		t.Fatal("裸字符串不是角色列表，不应被识别（角色在写入前已统一归一化成数组）")
	}
}
