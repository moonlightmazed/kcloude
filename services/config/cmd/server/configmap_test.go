package main

import (
	"strings"
	"testing"
)

func TestConfigMapBinaryDataFromBody(t *testing.T) {
	decoded, err := binaryDataFromBody(map[string]any{
		"blob":   "aGVsbG8=",
		"empty":  "",
		"binary": "AAEC",
	})
	if err != nil {
		t.Fatalf("binaryDataFromBody: %v", err)
	}
	if string(decoded["blob"]) != "hello" || len(decoded["empty"]) != 0 || len(decoded["binary"]) != 3 {
		t.Fatalf("decoded = %#v", decoded)
	}
	if _, err := binaryDataFromBody(map[string]any{"bad": "not-base64!!"}); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("invalid base64 should identify key, got %v", err)
	}
}

func TestConfigMapImmutableGuard(t *testing.T) {
	if err := configMapImmutableGuard(true, map[string]any{"data": map[string]any{"a": "b"}}); err == nil {
		t.Fatal("immutable ConfigMap data update must be rejected")
	}
	if err := configMapImmutableGuard(true, map[string]any{"binaryData": map[string]any{"blob": "AA=="}}); err == nil {
		t.Fatal("immutable ConfigMap binaryData update must be rejected")
	}
	if err := configMapImmutableGuard(true, map[string]any{"immutable": false}); err == nil {
		t.Fatal("immutable ConfigMap cannot be changed back to mutable")
	}
	if err := configMapImmutableGuard(true, map[string]any{"immutable": true}); err != nil {
		t.Fatalf("keeping immutable=true should be allowed: %v", err)
	}
	if err := configMapImmutableGuard(false, map[string]any{"data": map[string]any{"a": "b"}}); err != nil {
		t.Fatalf("mutable ConfigMap update should be allowed: %v", err)
	}
}
