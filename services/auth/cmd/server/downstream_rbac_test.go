package main

import "testing"

func TestDownstreamSubjectForBindingSupportsServiceAccount(t *testing.T) {
	subject, err := downstreamSubjectForBinding(map[string]any{"serviceAccount": "apps/runner"})
	if err != nil || subject.Kind != "ServiceAccount" || subject.Namespace != "apps" || subject.Name != "runner" {
		t.Fatalf("serviceAccount subject = %#v, err=%v", subject, err)
	}
	subject, err = downstreamSubjectForBinding(map[string]any{"serviceAccountName": "runner", "serviceAccountNamespace": "apps"})
	if err != nil || subject.Kind != "ServiceAccount" || subject.Namespace != "apps" || subject.Name != "runner" {
		t.Fatalf("serviceAccountName subject = %#v, err=%v", subject, err)
	}
	if _, err := downstreamSubjectForBinding(map[string]any{"serviceAccount": "runner"}); err == nil {
		t.Fatal("serviceAccount without namespace must fail")
	}
	subject, err = downstreamSubjectForBinding(map[string]any{"userName": "alice"})
	if err != nil || subject.Kind != "User" || subject.Name != "alice" {
		t.Fatalf("user subject = %#v, err=%v", subject, err)
	}
}

func TestGuestClusterRoleRulesReadAndCreateOnly(t *testing.T) {
	rules, ok := customClusterRoleRules(guestClusterRole)
	if !ok || len(rules) == 0 {
		t.Fatal("缺少 kcloude-guest 下游 ClusterRole 规则")
	}
	hasRead := false
	hasCreateDeployment := false
	for _, rule := range rules {
		for _, verb := range rule.Verbs {
			if verb == "update" || verb == "delete" || verb == "*" {
				t.Fatalf("游客下游 ClusterRole 不应包含 %s 权限: %#v", verb, rule)
			}
			if verb == "get" || verb == "list" || verb == "watch" {
				hasRead = true
			}
			if verb == "create" && containsString(rule.Resources, "deployments") {
				hasCreateDeployment = true
			}
		}
	}
	if !hasRead || !hasCreateDeployment {
		t.Fatalf("游客下游 ClusterRole 缺少读取或创建业务资源权限: %#v", rules)
	}
}
