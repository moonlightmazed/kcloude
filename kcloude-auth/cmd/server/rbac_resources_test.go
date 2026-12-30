package main

import "testing"

func TestValidateRoleTemplateAdministrative(t *testing.T) {
	if err := validateRoleTemplateExtras(map[string]any{"administrative": "yes"}); err == nil {
		t.Fatal("administrative 非布尔值应报错")
	}
	if err := validateRoleTemplateAdministrative(map[string]any{"administrative": true}, "project"); err == nil {
		t.Fatal("project context 不允许 administrative")
	}
	if err := validateRoleTemplateAdministrative(map[string]any{"administrative": true}, "cluster"); err != nil {
		t.Fatalf("cluster context 应允许 administrative: %v", err)
	}
}
