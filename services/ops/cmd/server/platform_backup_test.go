package main

import (
	"bytes"
	"reflect"
	"testing"
)

func TestPlatformBackupEncryptDecrypt(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	plain := []byte(`{"manifest":{"version":"kcloude-backup/v1"},"tables":{}}`)
	encrypted, err := encryptPlatformBackup(plain, key)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if bytes.Contains(encrypted, []byte("manifest")) {
		t.Fatal("encrypted payload must not contain plaintext")
	}
	decrypted, err := decryptPlatformBackup(encrypted, key)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if !bytes.Equal(decrypted, plain) {
		t.Fatalf("decrypted = %s", decrypted)
	}
	wrong := bytes.Repeat([]byte{8}, 32)
	if _, err := decryptPlatformBackup(encrypted, wrong); err == nil {
		t.Fatal("wrong key should fail")
	}
}

func TestValidateResourceSetBody(t *testing.T) {
	valid := map[string]any{
		"name": "custom",
		"selectors": map[string]any{
			"tables": []any{"system_settings"}, "includeSettings": true,
		},
	}
	if err := validateResourceSetBody(valid); err != nil {
		t.Fatalf("valid resource set rejected: %v", err)
	}
	invalid := map[string]any{"name": "bad", "selectors": map[string]any{"tables": "system_settings"}}
	if err := validateResourceSetBody(invalid); err == nil {
		t.Fatal("invalid tables type should fail")
	}
}

func TestIsCustomBenchmark(t *testing.T) {
	if !isCustomBenchmark(customInspection) || !isCustomBenchmark(customSecurity) {
		t.Fatal("builtin custom benchmarks should be recognized")
	}
	if isCustomBenchmark("cis-1.9") {
		t.Fatal("standard CIS benchmark must not be custom")
	}
}

func TestSelectResourceSetTablesFull(t *testing.T) {
	all := []string{"cluster_clusters", "system_settings", "system_token_secrets", "security_auth_configs", "ops_backup_jobs", "ops_platform_restores"}
	selectors := map[string]any{
		"tables": []any{}, "includeSettings": true, "includeKeyMaterial": true, "includeAuthProviders": true,
	}
	got := selectResourceSetTables(all, selectors)
	want := []string{"cluster_clusters", "security_auth_configs", "system_settings", "system_token_secrets"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tables = %#v, want %#v", got, want)
	}
}

func TestSelectResourceSetTablesExcludes(t *testing.T) {
	all := []string{"a", "b", "c"}
	selectors := map[string]any{"tables": []any{"a", "b"}, "excludeTables": []any{"b"}}
	got := selectResourceSetTables(all, selectors)
	if !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("tables = %#v", got)
	}
}
