package main

import (
	"strings"
	"testing"
)

func TestRenderUserKubeconfigUsesClusterBoundPlatformProxy(t *testing.T) {
	content, err := renderUserKubeconfig(userKubeconfigOptions{
		ClusterID:   "c-0123456789abcdef",
		ClusterName: `prod "cluster"`,
		Username:    "alice@example.com",
		Token:       "kc_abcdef0123456789",
		PublicURL:   "https://kcloude.example.com/",
		CAData:      "dGVzdC1jYQ==",
	})
	if err != nil {
		t.Fatalf("renderUserKubeconfig: %v", err)
	}
	for _, want := range []string{
		"server: https://kcloude.example.com/k8s/clusters/c-0123456789abcdef",
		`name: "prod \"cluster\""`,
		"name: alice@example.com",
		"token: kc_abcdef0123456789",
		"certificate-authority-data: dGVzdC1jYQ==",
		"current-context:",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("kubeconfig missing %q:\n%s", want, content)
		}
	}
	if strings.Count(content, "kc_abcdef0123456789") != 1 {
		t.Fatalf("kubeconfig token must appear once:\n%s", content)
	}
	if strings.Contains(content, "kubeconfigEnc") || strings.Contains(content, "cluster-admin") {
		t.Fatalf("kubeconfig leaked server credential:\n%s", content)
	}
}
