package main

import "testing"

func TestCleanupFailurePolicyToleratesAgentAndHostedModes(t *testing.T) {
	if !cleanupFailuresTolerated("agent") {
		t.Fatal("Agent mode cleanup must continue platform deletion and record warnings")
	}
	if !cleanupFailuresTolerated("hosted") {
		t.Fatal("hosted mode cleanup must continue platform deletion and record warnings")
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

func TestCleanupServiceURLsCoverEveryCrudModule(t *testing.T) {
	services, defaults := cleanupServiceURLs()
	seen := map[string]bool{}
	for _, key := range services {
		seen[key] = true
		if defaults[key] == "" {
			t.Errorf("清理服务 %s 缺少默认地址", key)
		}
	}
	// 所有通过 crud.Serve 启动、因而带 /internal/cleanup-cluster 的模块都必须在清理清单里。
	for _, key := range []string{
		"SVC_WORKLOAD", "SVC_NETWORK", "SVC_STORAGE", "SVC_CONFIG",
		"SVC_OBSERVABILITY", "SVC_OPS", "SVC_DELIVERY", "SVC_OPERATION", "SVC_SECURITY",
		"SVC_FLEET", "SVC_SYSTEM",
	} {
		if !seen[key] {
			t.Errorf("清理清单缺少 %s", key)
		}
	}
	if defaults["SVC_FLEET"] != "http://127.0.0.1:9012" || defaults["SVC_SYSTEM"] != "http://127.0.0.1:9011" {
		t.Fatalf("fleet/system 默认地址不正确: %v / %v", defaults["SVC_FLEET"], defaults["SVC_SYSTEM"])
	}
}
