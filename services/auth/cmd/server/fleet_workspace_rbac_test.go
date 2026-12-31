package main

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"kcloude/kcloude-auth/internal/rbac"
)

func TestFleetWorkspaceRulesMirrorInheritedPermissions(t *testing.T) {
	roles := map[string]rbac.GlobalRole{}
	for _, role := range rbac.DefaultGlobalRoles() {
		roles[role.Name] = role
	}
	member := roles["fleetworkspace-member"]
	rules := fleetWorkspaceRules(&member)
	if !policyRuleAllows(rules, "fleet.cattle.io", "gitrepos", "create") {
		t.Fatalf("fleetworkspace-member rules do not grant gitrepos create: %#v", rules)
	}
	if !policyRuleAllows(rules, "fleet.cattle.io", "bundles", "update") {
		t.Fatalf("fleetworkspace-member rules do not grant bundles update: %#v", rules)
	}
	if policyRuleAllows(rules, "fleet.cattle.io", "clusters", "delete") {
		t.Fatalf("fleetworkspace-member must not grant clusters delete: %#v", rules)
	}

	readonly := roles["fleetworkspace-readonly"]
	readonlyRules := fleetWorkspaceRules(&readonly)
	if !policyRuleAllows(readonlyRules, "fleet.cattle.io", "gitrepos", "get") {
		t.Fatalf("readonly rules missing gitrepos get: %#v", readonlyRules)
	}
	if policyRuleAllows(readonlyRules, "fleet.cattle.io", "gitrepos", "create") {
		t.Fatalf("readonly rules must not grant create: %#v", readonlyRules)
	}
}

func TestReconcileFleetWorkspaceBindingsCreatesAndCleansRoleBindings(t *testing.T) {
	roles := map[string]rbac.GlobalRole{}
	for _, role := range rbac.DefaultGlobalRoles() {
		roles[role.Name] = role
	}
	member := roles["fleetworkspace-member"]
	binding := rbac.FleetWorkspaceBinding{
		Name:           "grb-alice-member",
		UserName:       "alice",
		GlobalRoleName: "fleetworkspace-member",
		Role:           &member,
	}
	workspaces := []corev1.Namespace{
		{ObjectMeta: metav1.ObjectMeta{Name: "team-a", Labels: map[string]string{fleetWorkspaceNamespaceLabel: "true"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "team-b", Labels: map[string]string{fleetWorkspaceNamespaceLabel: "true"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "fleet-local", Labels: map[string]string{fleetWorkspaceNamespaceLabel: "true"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "unrelated"}},
	}
	desiredBindingName := fleetWorkspaceBindingName(binding)
	stale := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "old-managed-binding",
			Namespace: "team-a",
			Labels: map[string]string{
				downstreamManagedLabel:     "true",
				fleetWorkspaceBindingLabel: "true",
			},
		},
	}
	wrong := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      desiredBindingName,
			Namespace: "team-b",
			Labels: map[string]string{
				downstreamManagedLabel:     "true",
				fleetWorkspaceBindingLabel: "true",
			},
		},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "wrong-role"},
		Subjects: []rbacv1.Subject{{Kind: "User", APIGroup: "rbac.authorization.k8s.io", Name: "wrong-user"}},
	}
	client := k8sfake.NewSimpleClientset(stale, wrong)
	if err := reconcileFleetWorkspaceBindingsForClient(context.Background(), client, workspaces, []rbac.FleetWorkspaceBinding{binding}); err != nil {
		t.Fatalf("reconcileFleetWorkspaceBindingsForClient: %v", err)
	}
	roleName := fleetWorkspaceRoleName(binding.GlobalRoleName)
	if _, err := client.RbacV1().ClusterRoles().Get(context.Background(), roleName, metav1.GetOptions{}); err != nil {
		t.Fatalf("managed ClusterRole %s missing: %v", roleName, err)
	}
	for _, namespace := range []string{"team-a", "team-b"} {
		rb, err := client.RbacV1().RoleBindings(namespace).Get(context.Background(), desiredBindingName, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("RoleBinding missing in %s: %v", namespace, err)
		}
		if rb.RoleRef.Name != roleName || len(rb.Subjects) != 1 || rb.Subjects[0].Name != "alice" {
			t.Fatalf("RoleBinding in %s = %#v", namespace, rb)
		}
	}
	if _, err := client.RbacV1().RoleBindings("team-a").Get(context.Background(), "old-managed-binding", metav1.GetOptions{}); err == nil {
		t.Fatal("stale managed RoleBinding was not cleaned")
	}
	for _, namespace := range []string{"fleet-local", "unrelated"} {
		list, err := client.RbacV1().RoleBindings(namespace).List(context.Background(), metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Items) != 0 {
			t.Fatalf("unexpected RoleBindings in %s: %#v", namespace, list.Items)
		}
	}
}

func TestFleetWorkspaceRBACIgnoresMissingManagementCluster(t *testing.T) {
	if err := reconcileFleetWorkspaceBindings(context.Background(), nil, ""); err != nil {
		t.Fatalf("missing management cluster should be ignored: %v", err)
	}
}

func policyRuleAllows(rules []rbacv1.PolicyRule, group, resource, verb string) bool {
	for _, rule := range rules {
		if !stringSliceContains(rule.APIGroups, group) && !stringSliceContains(rule.APIGroups, "*") {
			continue
		}
		if (!stringSliceContains(rule.Resources, resource) && !stringSliceContains(rule.Resources, "*")) ||
			(!stringSliceContains(rule.Verbs, verb) && !stringSliceContains(rule.Verbs, "*")) {
			continue
		}
		return true
	}
	return false
}

func stringSliceContains(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}
