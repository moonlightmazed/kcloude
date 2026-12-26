package main

import "testing"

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
