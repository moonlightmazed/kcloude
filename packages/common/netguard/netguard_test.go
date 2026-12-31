package netguard

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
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

func TestSafeHTTPClientWithTLSUsesCustomRootCA(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_WEBHOOKS", "1")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	client := SafeHTTPClientWithTLS(5*time.Second, &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("request with custom CA failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok" {
		t.Fatalf("body = %q, want ok", body)
	}
}

func TestPreferIPv4OrdersDualStackCandidates(t *testing.T) {
	input := []net.IPAddr{
		{IP: net.ParseIP("2606:4700:20::681a:108")},
		{IP: net.ParseIP("104.26.0.8")},
		{IP: net.ParseIP("2606:4700:20::681a:8")},
		{IP: net.ParseIP("172.67.74.104")},
	}
	got := preferIPv4(input)
	if len(got) != len(input) {
		t.Fatalf("preferIPv4 changed candidate count: %d -> %d", len(input), len(got))
	}
	if got[0].IP.To4() == nil || got[1].IP.To4() == nil {
		t.Fatalf("IPv4 candidates must come first: %#v", got)
	}
	if got[2].IP.To4() != nil || got[3].IP.To4() != nil {
		t.Fatalf("IPv6 candidates must be preserved after IPv4: %#v", got)
	}
}
