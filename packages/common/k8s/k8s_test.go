package k8s

import (
	"strings"
	"testing"
)

const sampleKubeconfig = `apiVersion: v1
kind: Config
current-context: ctx-a
clusters:
- name: cluster-a
  cluster:
    server: https://10.0.0.1:6443
contexts:
- name: ctx-a
  context:
    cluster: cluster-a
    user: user-a
users:
- name: user-a
  user:
    token: dummy
`

func TestInspectKubeconfig(t *testing.T) {
	ctx, cluster, server, err := InspectKubeconfig([]byte(sampleKubeconfig))
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if ctx != "ctx-a" || cluster != "cluster-a" || server != "https://10.0.0.1:6443" {
		t.Fatalf("unexpected result: %s %s %s", ctx, cluster, server)
	}
}

func TestEncryptDecryptSecret(t *testing.T) {
	t.Setenv("JWT_SECRET", "unit-test-secret")
	enc, err := EncryptSecret(sampleKubeconfig)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if !strings.HasPrefix(enc, "enc:v1:") || strings.Contains(enc, "cluster-a") {
		t.Fatalf("unexpected ciphertext: %s", enc)
	}
	plain, err := DecryptSecret(enc)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if plain != sampleKubeconfig {
		t.Fatal("decrypted content mismatch")
	}
	t.Setenv("JWT_SECRET", "another-secret")
	if _, err := DecryptSecret(enc); err == nil {
		t.Fatal("expected decrypt failure with different key")
	}
}

func TestNewClientsContext(t *testing.T) {
	if _, err := NewClients([]byte(sampleKubeconfig), "ctx-a"); err != nil {
		t.Fatalf("new clients: %v", err)
	}
	if _, err := NewClients([]byte(sampleKubeconfig), "missing-context"); err == nil {
		t.Fatal("expected error for unknown context")
	}
}
