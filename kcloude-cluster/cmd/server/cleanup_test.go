package main

import "testing"

func TestCleanupFailurePolicyOnlyToleratesAgentMode(t *testing.T) {
	if !cleanupFailuresTolerated("agent") {
		t.Fatal("Agent mode cleanup must continue platform deletion and record warnings")
	}
	if cleanupFailuresTolerated("kubeconfig") {
		t.Fatal("kubeconfig mode must keep strict cleanup semantics")
	}
}

func TestAgentClusterRoleBindingNameIsClusterScoped(t *testing.T) {
	if got := agentClusterRoleBindingName("c-0123456789abcdef"); got != "kcloude-system-c-0123456789abcdef" {
		t.Fatalf("Agent ClusterRoleBinding name = %q", got)
	}
}
