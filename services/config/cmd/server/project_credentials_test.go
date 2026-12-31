package main

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestProjectCredentialKindFromSecretType(t *testing.T) {
	cases := map[corev1.SecretType]string{
		corev1.SecretTypeTLS:              "certificate",
		corev1.SecretTypeDockerConfigJson: "registrycredential",
		corev1.SecretTypeBasicAuth:        "basicauth",
		corev1.SecretTypeSSHAuth:          "sshauth",
	}
	for secretType, want := range cases {
		if got := projectCredentialKindForSecretType(secretType); got != want {
			t.Errorf("kind(%s) = %q, want %q", secretType, got, want)
		}
	}
}

func TestRegistryCredentialViewNeverReturnsPasswords(t *testing.T) {
	view := registryCredentialView("team-a", map[string]any{
		"registry.example.com": map[string]any{"username": "alice", "password": "secret", "auth": "c2VjcmV0", "email": "a@example.com"},
	})
	if view == nil {
		t.Fatal("expected registry view")
	}
	entry := view["registry.example.com"].(map[string]any)
	if _, exists := entry["password"]; exists {
		t.Fatal("password leaked in registry credential view")
	}
	if _, exists := entry["auth"]; exists {
		t.Fatal("auth leaked in registry credential view")
	}
	if entry["username"] != "alice" {
		t.Fatalf("username = %v", entry["username"])
	}
}
