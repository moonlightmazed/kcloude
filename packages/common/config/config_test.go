package config

import "testing"

func TestEnsureProductionSecrets(t *testing.T) {
	t.Setenv("APP_ENV", "prod")
	t.Setenv("JWT_SECRET", DefaultJWTSecret)
	if err := EnsureProductionSecrets(); err == nil {
		t.Fatal("expected error in prod with default JWT secret")
	}
	t.Setenv("JWT_SECRET", "a-long-random-production-secret-1234567890")
	t.Setenv("INTERNAL_TOKEN", DefaultInternalToken)
	if err := EnsureProductionSecrets(); err == nil {
		t.Fatal("expected error in prod with default internal token")
	}
	t.Setenv("INTERNAL_TOKEN", "a-long-random-internal-token-123456")
	if err := EnsureProductionSecrets(); err == nil {
		t.Fatal("expected error in prod without explicit kubeconfig encryption key")
	}
	t.Setenv("KUBECONFIG_ENC_KEY", "a-long-random-kubeconfig-key-123456")
	if err := EnsureProductionSecrets(); err != nil {
		t.Fatalf("unexpected error with custom secrets: %v", err)
	}
	t.Setenv("APP_ENV", "dev")
	if err := EnsureProductionSecrets(); err != nil {
		t.Fatalf("dev mode should allow default secret: %v", err)
	}
}
