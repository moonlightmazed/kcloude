package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

func TestValidatePSATemplateBody(t *testing.T) {
	valid := map[string]any{
		"name": "custom-restricted",
		"configuration": map[string]any{
			"defaults": map[string]any{
				"enforce": "restricted", "enforceVersion": "latest",
				"audit": "baseline", "auditVersion": "v1.30",
				"warn": "restricted", "warnVersion": "latest",
			},
			"exemptions": map[string]any{"usernames": []any{"system:serviceaccount:default:sa"}},
		},
	}
	if err := validatePSATemplateBody(valid); err != nil {
		t.Fatalf("valid template rejected: %v", err)
	}
	invalidLevel := map[string]any{
		"name":          "bad",
		"configuration": map[string]any{"defaults": map[string]any{"enforce": "strict"}},
	}
	if err := validatePSATemplateBody(invalidLevel); err == nil {
		t.Fatal("invalid level should fail")
	}
	invalidVersion := map[string]any{
		"name":          "bad-version",
		"configuration": map[string]any{"defaults": map[string]any{"enforce": "restricted", "enforceVersion": "v2.0"}},
	}
	if err := validatePSATemplateBody(invalidVersion); err == nil {
		t.Fatal("invalid version should fail")
	}
}

func TestPSATemplateLabels(t *testing.T) {
	labels := psaTemplateLabels(map[string]any{
		"defaults": map[string]any{"enforce": "restricted", "audit": "baseline", "warnVersion": "latest"},
	})
	if labels[psaEnforceLabel] != "restricted" || labels[psaEnforceLabel+"-version"] != "latest" {
		t.Fatalf("labels = %#v", labels)
	}
	if labels[psaAuditLabel] != "baseline" || labels[psaWarnLabel] != "" {
		t.Fatalf("labels = %#v", labels)
	}
}

func TestParseCertificateSecret(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "p6.example.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(10 * 24 * time.Hour),
		DNSNames:     []string{"p6.example.test"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	items := parseCertificateSecret("default", "p6-tls", pemBytes, time.Now())
	if len(items) != 1 {
		t.Fatalf("items = %#v", items)
	}
	if items[0].CommonName != "p6.example.test" || items[0].DaysRemaining < 9 || items[0].DaysRemaining > 10 || !items[0].SelfSigned {
		t.Fatalf("certificate = %#v", items[0])
	}
}

func TestPSANamespaceExclusions(t *testing.T) {
	for _, name := range []string{"kube-system", "cattle-monitoring-system", "cis-operator-system", "kcloude-system", "security-scan"} {
		if !isPSAExcludedNamespace(name) {
			t.Fatalf("%s should be excluded from default PSA labels", name)
		}
	}
	for _, name := range []string{"default", "p6-psa-test", "my-app"} {
		if isPSAExcludedNamespace(name) {
			t.Fatalf("%s should not be excluded from default PSA labels", name)
		}
	}
	if !hasPSALabels(map[string]string{psaEnforceLabel: "baseline"}) {
		t.Fatal("existing PSA label should be detected")
	}
	if hasPSALabels(map[string]string{"app": "demo"}) {
		t.Fatal("unrelated labels must not count as PSA labels")
	}
}
