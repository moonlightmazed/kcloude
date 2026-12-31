package k8s

import (
	"encoding/json"
	"strings"
	"testing"
)

func toJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

func TestProtectedNamespacesAreAlwaysDeniedToNonAdmin(t *testing.T) {
	for _, ns := range []string{"kube-system", "kube-public", "kcloude-system", "cattle-system"} {
		if !IsProtectedNamespace(ns) {
			t.Errorf("%s should be protected", ns)
		}
	}
	if IsProtectedNamespace("team-a") {
		t.Fatal("ordinary project namespace must not be protected")
	}
}

func TestRedactKubernetesSecretValues(t *testing.T) {
	obj := map[string]any{
		"metadata":   map[string]any{"name": "demo"},
		"data":       map[string]any{"password": "c2VjcmV0"},
		"stringData": map[string]any{"token": "raw-secret"},
	}
	redacted := RedactKubernetesObject("Secret", obj)
	if strings.Contains(strings.ToLower(toJSON(t, redacted)), "c2vjcmv0") || strings.Contains(toJSON(t, redacted), "raw-secret") {
		t.Fatalf("secret values leaked: %#v", redacted)
	}
	data := redacted["data"].(map[string]any)
	if data["password"] != "***" {
		t.Fatalf("data redaction = %#v", data)
	}
}
