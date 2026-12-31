package main

import (
	"encoding/pem"
	"strings"
	"testing"
)

func TestValidateAgentTLSMode(t *testing.T) {
	if err := validateAgentTLSMode(agentManifestOptions{ServerURL: "wss://example.com", TLSMode: "strict"}); err != nil {
		t.Fatalf("strict wss rejected: %v", err)
	}
	if err := validateAgentTLSMode(agentManifestOptions{ServerURL: "ws://example.com", TLSMode: "strict"}); err == nil {
		t.Fatal("strict ws must be rejected")
	}
	if err := validateAgentTLSMode(agentManifestOptions{ServerURL: "ws://example.com", TLSMode: "system-store"}); err != nil {
		t.Fatalf("system-store ws rejected: %v", err)
	}
	if err := validateAgentTLSMode(agentManifestOptions{ServerURL: "wss://example.com", TLSMode: "invalid"}); err == nil {
		t.Fatal("invalid TLS mode must be rejected")
	}
	badPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("bad")}))
	if err := validateAgentTLSMode(agentManifestOptions{ServerURL: "wss://example.com", TLSMode: "strict", CACerts: badPEM}); err == nil || !strings.Contains(err.Error(), "解析失败") {
		t.Fatalf("invalid CA cert error = %v", err)
	}
}
