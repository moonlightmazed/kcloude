package main

import "testing"

func TestPSANamespaceLabelsFromBody(t *testing.T) {
	labels, err := psaNamespaceLabelsFromBody(map[string]any{
		"enforce": "restricted", "enforceVersion": "latest", "audit": "baseline", "warn": "restricted",
	})
	if err != nil {
		t.Fatalf("valid body rejected: %v", err)
	}
	if labels["pod-security.kubernetes.io/enforce"] != "restricted" || labels["pod-security.kubernetes.io/audit"] != "baseline" {
		t.Fatalf("labels = %#v", labels)
	}
	if _, err := psaNamespaceLabelsFromBody(map[string]any{"enforce": "strict"}); err == nil {
		t.Fatal("invalid level should fail")
	}
	if _, err := psaNamespaceLabelsFromBody(map[string]any{}); err == nil {
		t.Fatal("empty body should fail")
	}
}
