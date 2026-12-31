package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	kubeutil "kcloude/kcloude-common/k8s"
)

func TestBuildProjectDefaultNetworkPolicyMatchesRancherSemantics(t *testing.T) {
	policy := buildProjectDefaultNetworkPolicy("team-a", "tenant-a", "system")
	if policy.Name != "np-default" || policy.Namespace != "team-a" {
		t.Fatalf("policy identity = %s/%s", policy.Namespace, policy.Name)
	}
	if policy.Labels[projectIDLabel] != "tenant-a" || policy.Labels["cattle.io/creator"] != "norman" {
		t.Fatalf("labels = %#v", policy.Labels)
	}
	if len(policy.Spec.Ingress) != 1 || len(policy.Spec.Ingress[0].From) != 2 {
		t.Fatalf("ingress peers = %#v", policy.Spec.Ingress)
	}
	if policy.Spec.Ingress[0].From[0].NamespaceSelector.MatchLabels[projectIDLabel] != "tenant-a" {
		t.Fatalf("same project selector = %#v", policy.Spec.Ingress[0].From[0])
	}
	if policy.Spec.Ingress[0].From[1].NamespaceSelector.MatchLabels[projectIDLabel] != "system" {
		t.Fatalf("system selector = %#v", policy.Spec.Ingress[0].From[1])
	}
}

func TestBuildSystemProjectAllowAllNetworkPolicy(t *testing.T) {
	policy := buildSystemProjectAllowAllNetworkPolicy("kube-system", "system")
	if policy.Name != "np-default-allow-all" {
		t.Fatalf("name = %q", policy.Name)
	}
	if len(policy.Spec.Ingress) != 1 || len(policy.Spec.Egress) != 1 {
		t.Fatalf("allow-all rules = %#v / %#v", policy.Spec.Ingress, policy.Spec.Egress)
	}
}


func TestApplyProjectNetworkPolicyDisabledDeletesOnlyRancherManagedPolicies(t *testing.T) {
	managed := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "np-default", Namespace: "team-a", Labels: map[string]string{rancherPolicyCreatorLabel: rancherPolicyCreatorValue}},
	}
	userPolicy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "user-policy", Namespace: "team-a"},
	}
	client := k8sfake.NewSimpleClientset(managed, userPolicy)
	clients := &kubeutil.Clients{Kube: client}
	if err := applyProjectNetworkPolicy(context.Background(), clients, "team-a", map[string]any{"code": "tenant-a"}, false); err != nil {
		t.Fatalf("applyProjectNetworkPolicy disabled: %v", err)
	}
	if _, err := client.NetworkingV1().NetworkPolicies("team-a").Get(context.Background(), "np-default", metav1.GetOptions{}); err == nil {
		t.Fatal("managed np-default should be deleted when enableNetworkPolicy=false")
	}
	if _, err := client.NetworkingV1().NetworkPolicies("team-a").Get(context.Background(), "user-policy", metav1.GetOptions{}); err != nil {
		t.Fatalf("user policy must be preserved: %v", err)
	}
	if err := applyProjectNetworkPolicy(context.Background(), clients, "team-a", map[string]any{"code": "tenant-a"}, true); err != nil {
		t.Fatalf("applyProjectNetworkPolicy enabled: %v", err)
	}
	created, err := client.NetworkingV1().NetworkPolicies("team-a").Get(context.Background(), "np-default", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("np-default should be recreated when enabled: %v", err)
	}
	if created.Labels[projectIDLabel] != "tenant-a" {
		t.Fatalf("project label = %#v", created.Labels)
	}
}

func TestClusterNetworkPolicyEnabledReadsClusterMetadata(t *testing.T) {
	clusterService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/clusters/demo" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"name":"demo","enableNetworkPolicy":false}}`))
	}))
	defer clusterService.Close()
	t.Setenv("SVC_CLUSTER", clusterService.URL)
	if clusterNetworkPolicyEnabled(context.Background(), "demo") {
		t.Fatal("enableNetworkPolicy=false should disable project network policies")
	}
	if !clusterNetworkPolicyEnabled(context.Background(), "missing") {
		t.Fatal("missing cluster metadata should keep existing default policy behavior")
	}
}
