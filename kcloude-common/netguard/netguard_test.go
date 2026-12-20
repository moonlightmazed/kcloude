package netguard

import (
	"context"
	"testing"
)

func TestValidateURLRejectsUnsafeTargets(t *testing.T) {
	ctx := context.Background()
	cases := []string{
		"file:///etc/passwd",
		"http://127.0.0.1:8080/hook",
		"http://localhost:8080/hook",
		"http://[::1]:8080/hook",
		"http://169.254.169.254/latest/meta-data",
		"http://10.0.0.1/hook",
		"http://user:pass@example.com/hook",
	}
	for _, raw := range cases {
		if _, err := ValidateURL(ctx, raw); err == nil {
			t.Errorf("ValidateURL(%q) should fail", raw)
		}
	}
}

func TestValidateURLAllowsPrivateWhenConfigured(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_WEBHOOKS", "1")
	if _, err := ValidateURL(context.Background(), "http://127.0.0.1:1234/hook"); err != nil {
		t.Fatalf("expected private URL allowed with override, got %v", err)
	}
}
