package main

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func TestKubeconfigTokenTTLDefaultsAndBounds(t *testing.T) {
	if got, err := kubeconfigTokenTTL(""); err != nil || got != 30*24*time.Hour {
		t.Fatalf("default TTL = %v, %v; want 30d", got, err)
	}
	for _, raw := range []string{"1d", "30d", "90d", "2160h"} {
		if _, err := kubeconfigTokenTTL(raw); err != nil {
			t.Errorf("TTL %q should be valid: %v", raw, err)
		}
	}
	for _, raw := range []string{"0d", "91d", "永不", "never", "-1d", "bad"} {
		if _, err := kubeconfigTokenTTL(raw); err == nil {
			t.Errorf("TTL %q should be rejected", raw)
		}
	}
}

func TestKubeconfigTokenAccessibleOnlyByOwnerOrAdmin(t *testing.T) {
	entry := map[string]any{"username": "alice"}
	if !kubeconfigTokenAccessible(entry, "alice", false) {
		t.Fatal("token owner must be able to manage the token")
	}
	if kubeconfigTokenAccessible(entry, "bob", false) {
		t.Fatal("another user must not manage someone else's kubeconfig token")
	}
	if !kubeconfigTokenAccessible(entry, "admin", true) {
		t.Fatal("platform admin must be able to manage any kubeconfig token")
	}
}

func openSystemP2TestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("KCLOUDE_E2E_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("未设置 KCLOUDE_E2E_MYSQL_DSN，跳过系统 Token MySQL 集成测试")
	}
	conn, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open mysql: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.Exec("DROP TABLE IF EXISTS `system_token_secrets`"); err != nil {
		t.Fatalf("drop token table: %v", err)
	}
	if err := ensureTokenTable(context.Background(), conn); err != nil {
		t.Fatalf("ensure token table: %v", err)
	}
	return conn
}

func TestKubeconfigTokenLifecycleHashBindingAndRevocation(t *testing.T) {
	conn := openSystemP2TestDB(t)
	ctx := context.Background()
	raw, entry, err := createKubeconfigToken(ctx, conn, kubeconfigTokenRequest{
		Name: "alice-orbstack", Username: "alice", ClusterID: "c-0123456789abcdef", TTL: "30d", CreatedBy: "admin",
	})
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	if !strings.HasPrefix(raw, "kc_") || !strings.HasPrefix(valueString(entry["token"]), "kc_****_") {
		t.Fatalf("raw/entry = %q / %#v", raw, entry)
	}
	var storedName string
	var storedData []byte
	if err := conn.QueryRowContext(ctx, "SELECT name, data FROM `system_token_secrets` LIMIT 1").Scan(&storedName, &storedData); err != nil {
		t.Fatalf("read stored token: %v", err)
	}
	if storedName != hashToken(raw) {
		t.Fatalf("stored name = %q, want hash %q", storedName, hashToken(raw))
	}
	if strings.Contains(string(storedData), raw) || strings.Contains(string(storedData), hashToken(raw)) {
		t.Fatal("stored JSON must not contain raw token or its hash")
	}
	listed, err := listKubeconfigTokens(ctx, conn, "c-0123456789abcdef")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(listed) != 1 || strings.Contains(strings.Join([]string{valueString(listed[0]["token"]), valueString(listed[0]["kind"])}, ","), raw) {
		t.Fatalf("listed = %#v", listed)
	}
	verified, err := verifyKubeconfigToken(ctx, conn, raw, "c-0123456789abcdef")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if valueString(verified["username"]) != "alice" {
		t.Fatalf("verified = %#v", verified)
	}
	if _, err := verifyKubeconfigToken(ctx, conn, raw, "c-ffffffffffffffff"); err == nil {
		t.Fatal("token bound to one cluster must not work for another")
	}
	if _, err := revokeKubeconfigToken(ctx, conn, "c-0123456789abcdef", uint64Value(entry["_id"]), "admin"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := verifyKubeconfigToken(ctx, conn, raw, "c-0123456789abcdef"); err == nil {
		t.Fatal("revoked kubeconfig token must fail immediately")
	}
}

func TestExpiredKubeconfigTokenIsRejected(t *testing.T) {
	conn := openSystemP2TestDB(t)
	ctx := context.Background()
	raw, entry, err := createKubeconfigToken(ctx, conn, kubeconfigTokenRequest{
		Username: "alice", ClusterID: "c-0123456789abcdef", TTL: "1d",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if _, err := conn.ExecContext(ctx,
		"UPDATE `system_token_secrets` SET data = JSON_SET(data, '$.expiresAt', ?) WHERE id = ?",
		past, uint64Value(entry["_id"]),
	); err != nil {
		t.Fatalf("expire token: %v", err)
	}
	if _, err := verifyKubeconfigToken(ctx, conn, raw, "c-0123456789abcdef"); err == nil {
		t.Fatal("expired kubeconfig token must be rejected")
	}
}
