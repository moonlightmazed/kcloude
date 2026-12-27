package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestBindingSyncStatusDefersOfflineCluster(t *testing.T) {
	if status, message := bindingSyncState(nil); status != "Active" || message != "" {
		t.Fatalf("success state = %q %q", status, message)
	}
	status, message := bindingSyncState(errors.New("集群 Agent 未连接"))
	if status != "Pending" || !strings.Contains(message, "Agent 未连接") {
		t.Fatalf("offline state = %q %q, want Pending with error detail", status, message)
	}
}

func TestKubernetesRoleForTemplateMapsNodeRoles(t *testing.T) {
	cases := map[string]string{
		"nodes-manage":       "kcloude-nodes-manage",
		"nodes-view":         "kcloude-nodes-view",
		"monitoring-ui-view": "view",
	}
	for template, want := range cases {
		got, err := kubernetesRoleForTemplate(template)
		if err != nil {
			t.Fatalf("kubernetesRoleForTemplate(%q) failed: %v", template, err)
		}
		if got != want {
			t.Fatalf("kubernetesRoleForTemplate(%q) = %q, want %q", template, got, want)
		}
	}
}

func TestNodeClusterRoleRulesMatchNodeOperations(t *testing.T) {
	cases := map[string][]rbacv1.PolicyRule{
		"kcloude-nodes-manage": {
			{
				APIGroups: []string{""},
				Resources: []string{"nodes"},
				Verbs:     []string{"get", "list", "watch", "update", "patch"},
			},
			{
				APIGroups: []string{""},
				Resources: []string{"pods"},
				Verbs:     []string{"get", "list", "watch"},
			},
			{
				APIGroups: []string{""},
				Resources: []string{"pods/eviction"},
				Verbs:     []string{"create"},
			},
		},
		"kcloude-nodes-view": {
			{
				APIGroups: []string{""},
				Resources: []string{"nodes"},
				Verbs:     []string{"get", "list", "watch"},
			},
		},
	}
	for role, want := range cases {
		got, ok := customClusterRoleRules(role)
		if !ok {
			t.Fatalf("customClusterRoleRules(%q) should recognize the managed role", role)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("customClusterRoleRules(%q) = %#v, want %#v", role, got, want)
		}
	}
	if _, ok := customClusterRoleRules("cluster-admin"); ok {
		t.Fatal("Kubernetes built-in roles must not be treated as custom roles")
	}
}

func TestEnsureClusterRoleCreatesAndRepairsManagedRules(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()

	if err := ensureClusterRole(ctx, client, "kcloude-nodes-manage"); err != nil {
		t.Fatalf("create managed ClusterRole: %v", err)
	}
	got, err := client.RbacV1().ClusterRoles().Get(ctx, "kcloude-nodes-manage", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read created ClusterRole: %v", err)
	}
	wantRules, _ := customClusterRoleRules("kcloude-nodes-manage")
	if !reflect.DeepEqual(got.Rules, wantRules) {
		t.Fatalf("created rules = %#v, want %#v", got.Rules, wantRules)
	}
	if got.Labels[downstreamManagedLabel] != "true" {
		t.Fatalf("created labels = %v, want managed label", got.Labels)
	}

	got.Rules = nil
	if _, err := client.RbacV1().ClusterRoles().Update(ctx, got, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("drift ClusterRole: %v", err)
	}
	if err := ensureClusterRole(ctx, client, "kcloude-nodes-manage"); err != nil {
		t.Fatalf("repair managed ClusterRole: %v", err)
	}
	got, err = client.RbacV1().ClusterRoles().Get(ctx, "kcloude-nodes-manage", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read repaired ClusterRole: %v", err)
	}
	if !reflect.DeepEqual(got.Rules, wantRules) {
		t.Fatalf("repaired rules = %#v, want %#v", got.Rules, wantRules)
	}
}
