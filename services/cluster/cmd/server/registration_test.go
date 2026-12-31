package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

var testClusterIDPattern = regexp.MustCompile(`^c-[0-9a-f]{16}$`)

func TestNewClusterIDIsStableFormatAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id, err := newClusterID()
		if err != nil {
			t.Fatalf("newClusterID failed: %v", err)
		}
		if !testClusterIDPattern.MatchString(id) {
			t.Fatalf("clusterId = %q, want c- + 16 lower-case hex chars", id)
		}
		if seen[id] {
			t.Fatalf("duplicate clusterId %q", id)
		}
		seen[id] = true
	}
}

func TestParseRegistrationTTL(t *testing.T) {
	def, err := parseRegistrationTTL("", "1h")
	if err != nil || def != time.Hour {
		t.Fatalf("default TTL = %v, %v; want 1h", def, err)
	}
	for _, raw := range []string{"1m", "60m", "168h"} {
		if _, err := parseRegistrationTTL(raw, "1h"); err != nil {
			t.Errorf("TTL %q should be valid: %v", raw, err)
		}
	}
	for _, raw := range []string{"59s", "169h", "not-a-duration", "0s", "-1m"} {
		if _, err := parseRegistrationTTL(raw, "1h"); err == nil {
			t.Errorf("TTL %q should be rejected", raw)
		}
	}
}

func TestAgentManifestContainsBootstrapOnlyAndRequiresWSSInProduction(t *testing.T) {
	manifest, err := renderAgentManifest(agentManifestOptions{
		ServerURL:         "https://kcloude.example.com",
		Image:             "registry.example.com/kcloude-agent:v1.2.3",
		ClusterID:         "c-0123456789abcdef",
		ClusterName:       "prod\"cluster",
		RegistrationToken: "crt_abcdef0123456789",
		Production:        true,
	})
	if err != nil {
		t.Fatalf("render manifest: %v", err)
	}
	for _, want := range []string{
		"name: kcloude-system",
		"name: kcloude-agent",
		"kind: Namespace",
		"kind: ServiceAccount",
		"kind: ClusterRoleBinding",
		"name: cluster-admin",
		"kind: Secret",
		"name: kcloude-agent-identity",
		"crt_abcdef0123456789",
		"registry.example.com/kcloude-agent:v1.2.3",
		"wss://kcloude.example.com",
		"c-0123456789abcdef",
		"replicas: 1",
	} {
		if !strings.Contains(manifest, want) {
			t.Errorf("manifest missing %q", want)
		}
	}
	if n := strings.Count(manifest, "crt_abcdef0123456789"); n != 1 {
		t.Fatalf("registration token must appear only once (in the identity Secret), got %d", n)
	}
	if !strings.Contains(manifest, `value: "prod\"cluster"`) {
		t.Fatalf("cluster name was not safely YAML escaped:\n%s", manifest)
	}
	if _, err := renderAgentManifest(agentManifestOptions{
		ServerURL:         "http://kcloude.example.com",
		Image:             "kcloude-agent:dev",
		ClusterID:         "c-0123456789abcdef",
		ClusterName:       "prod",
		RegistrationToken: "crt_abcdef0123456789",
		Production:        true,
	}); err == nil {
		t.Fatal("production manifest must reject non-WSS server URL")
	}
}

func openP2TestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("KCLOUDE_E2E_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("未设置 KCLOUDE_E2E_MYSQL_DSN，跳过 P2 MySQL 集成测试")
	}
	conn, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open mysql: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.Ping(); err != nil {
		t.Fatalf("ping mysql: %v", err)
	}
	for _, table := range []string{"cluster_clusters", "cluster_registration_tokens"} {
		if _, err := conn.Exec("DROP TABLE IF EXISTS `" + table + "`"); err != nil {
			t.Fatalf("drop %s: %v", table, err)
		}
	}
	if _, err := conn.Exec(`CREATE TABLE cluster_clusters (
		id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
		name VARCHAR(255) NOT NULL DEFAULT '',
		data JSON NOT NULL,
		PRIMARY KEY (id),
		KEY idx_name (name)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`); err != nil {
		t.Fatalf("create cluster table: %v", err)
	}
	return conn
}

func TestClusterIdentityBackfillIsStableAndUnique(t *testing.T) {
	conn := openP2TestDB(t)
	ctx := context.Background()
	for _, name := range []string{"legacy-a", "legacy-b"} {
		raw, _ := json.Marshal(map[string]any{"name": name, "status": "Healthy"})
		if _, err := conn.ExecContext(ctx, "INSERT INTO cluster_clusters (name, data) VALUES (?, ?)", name, raw); err != nil {
			t.Fatalf("insert legacy cluster: %v", err)
		}
	}
	if err := ensureClusterIdentitySchema(ctx, conn); err != nil {
		t.Fatalf("ensure schema: %v", err)
	}
	if err := ensureClusterIdentitySchema(ctx, conn); err != nil {
		t.Fatalf("ensure schema is not idempotent: %v", err)
	}
	rows, err := conn.QueryContext(ctx, "SELECT name, cluster_id, data FROM cluster_clusters ORDER BY id")
	if err != nil {
		t.Fatalf("query clusters: %v", err)
	}
	defer rows.Close()
	ids := map[string]bool{}
	for rows.Next() {
		var name, id string
		var raw []byte
		if err := rows.Scan(&name, &id, &raw); err != nil {
			t.Fatalf("scan cluster: %v", err)
		}
		if !testClusterIDPattern.MatchString(id) {
			t.Fatalf("%s cluster_id = %q", name, id)
		}
		if ids[id] {
			t.Fatalf("duplicate cluster_id %q", id)
		}
		ids[id] = true
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatalf("decode data: %v", err)
		}
		if data["clusterId"] != id {
			t.Fatalf("%s data.clusterId = %v, column = %q", name, data["clusterId"], id)
		}
	}
}

func TestRegistrationTokenIsHashedOneTimeAndResetRevokes(t *testing.T) {
	conn := openP2TestDB(t)
	ctx := context.Background()
	if err := ensureClusterIdentitySchema(ctx, conn); err != nil {
		t.Fatalf("ensure cluster schema: %v", err)
	}
	if err := ensureRegistrationSchema(ctx, conn); err != nil {
		t.Fatalf("ensure registration schema: %v", err)
	}
	imported, err := createAgentImport(ctx, conn, map[string]any{
		"name": "orbstack", "createdBy": "alice", "ttl": "1h",
	})
	if err != nil {
		t.Fatalf("createAgentImport: %v", err)
	}
	rawToken, _ := imported["registrationToken"].(string)
	clusterID, _ := imported["clusterId"].(string)
	if !strings.HasPrefix(rawToken, "crt_") || clusterID == "" {
		t.Fatalf("import result = %#v", imported)
	}
	var storedHash string
	var storedRaw []byte
	if err := conn.QueryRowContext(ctx, "SELECT name, data FROM cluster_registration_tokens ORDER BY id DESC LIMIT 1").Scan(&storedHash, &storedRaw); err != nil {
		t.Fatalf("query token: %v", err)
	}
	if storedHash == rawToken || storedHash != hashSecret(rawToken) {
		t.Fatal("registration token must be stored as SHA-256 hash, not plaintext")
	}
	if strings.Contains(string(storedRaw), rawToken) {
		t.Fatal("token JSON contains plaintext token")
	}
	record, err := consumeRegistrationToken(ctx, conn, clusterID, rawToken)
	if err != nil {
		t.Fatalf("first consume failed: %v", err)
	}
	if got := targetName(record["createdBy"]); got != "alice" {
		t.Fatalf("createdBy = %q", got)
	}
	if _, err := consumeRegistrationToken(ctx, conn, clusterID, rawToken); err == nil {
		t.Fatal("replayed registration token must be rejected")
	}
	reset, err := resetClusterRegistration(ctx, conn, clusterID, "bob", "1h")
	if err != nil {
		t.Fatalf("reset registration: %v", err)
	}
	newToken, _ := reset["registrationToken"].(string)
	if newToken == "" || newToken == rawToken {
		t.Fatal("reset must issue a different raw token")
	}
	if _, err := consumeRegistrationToken(ctx, conn, clusterID, newToken); err != nil {
		t.Fatalf("new token should work: %v", err)
	}
	var active int
	if err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM cluster_registration_tokens WHERE cluster_id = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) = 'Active'",
		clusterID,
	).Scan(&active); err != nil {
		t.Fatalf("count active: %v", err)
	}
	if active != 0 {
		t.Fatalf("active token count = %d, want 0 after use/reset", active)
	}
}

func TestExpiredRegistrationTokenIsRejected(t *testing.T) {
	conn := openP2TestDB(t)
	ctx := context.Background()
	if err := ensureClusterIdentitySchema(ctx, conn); err != nil {
		t.Fatalf("ensure cluster schema: %v", err)
	}
	if err := ensureRegistrationSchema(ctx, conn); err != nil {
		t.Fatalf("ensure registration schema: %v", err)
	}
	imported, err := createAgentImport(ctx, conn, map[string]any{
		"name": "expired-cluster", "createdBy": "alice", "ttl": "1h",
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	clusterID, _ := imported["clusterId"].(string)
	rawToken, _ := imported["registrationToken"].(string)
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if _, err := conn.ExecContext(ctx,
		"UPDATE cluster_registration_tokens SET data = JSON_SET(data, '$.expiresAt', ?) WHERE cluster_id = ?",
		past, clusterID,
	); err != nil {
		t.Fatalf("expire token: %v", err)
	}
	if _, err := consumeRegistrationToken(ctx, conn, clusterID, rawToken); err == nil {
		t.Fatal("expired registration token must be rejected")
	}
}

func TestAgentRegistrationRotatesCredentialAndRejectsReplay(t *testing.T) {
	conn := openP2TestDB(t)
	ctx := context.Background()
	if err := ensureClusterIdentitySchema(ctx, conn); err != nil {
		t.Fatalf("ensure cluster schema: %v", err)
	}
	if err := ensureRegistrationSchema(ctx, conn); err != nil {
		t.Fatalf("ensure registration schema: %v", err)
	}
	imported, err := createAgentImport(ctx, conn, map[string]any{"name": "agent-cluster", "createdBy": "alice", "ttl": "1h"})
	if err != nil {
		t.Fatalf("create import: %v", err)
	}
	clusterID := targetName(imported["clusterId"])
	rawToken := targetName(imported["registrationToken"])
	credential, cluster, err := registerAgent(ctx, conn, clusterID, rawToken, agentRegistrationRequest{
		AgentVersion:      "dev-test",
		KubernetesVersion: "v1.36.5+orb1",
		Capabilities:      []string{"nodes", "workloads", "network", "config", "storage", "hpa"},
	})
	if err != nil {
		t.Fatalf("registerAgent: %v", err)
	}
	if !strings.HasPrefix(credential, agentCredentialPrefix) || len(credential) < 40 {
		t.Fatalf("credential = %q", credential)
	}
	if targetName(cluster["agentCredentialHash"]) != hashSecret(credential) {
		t.Fatal("cluster must store only the agent credential hash")
	}
	if strings.Contains(targetName(cluster["agentCredentialHash"]), credential) {
		t.Fatal("raw agent credential stored in cluster record")
	}
	if targetName(cluster["agentStatus"]) != "Registered" || targetName(cluster["agentVersion"]) != "dev-test" {
		t.Fatalf("cluster registration fields = %#v", cluster)
	}
	if _, _, err := registerAgent(ctx, conn, clusterID, rawToken, agentRegistrationRequest{AgentVersion: "replay"}); err == nil {
		t.Fatal("replayed registration token must fail")
	}
	if _, err := authenticateAgentCredential(ctx, conn, clusterID, credential); err != nil {
		t.Fatalf("registered credential should authenticate: %v", err)
	}
	if _, err := authenticateAgentCredential(ctx, conn, clusterID, "ka_invalid"); err == nil {
		t.Fatal("invalid credential must fail")
	}
	if _, err := resetClusterRegistration(ctx, conn, clusterID, "bob", "1h"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if _, err := authenticateAgentCredential(ctx, conn, clusterID, credential); err == nil {
		t.Fatal("reset must invalidate the old long-lived agent credential")
	}
}

func TestAgentManifestInjectsClusterEnvVars(t *testing.T) {
	manifest, err := renderAgentManifest(agentManifestOptions{
		ServerURL: "https://kcloude.example.com", Image: "kcloude-agent:dev",
		ClusterID: "c-0123456789abcdef", ClusterName: "prod", RegistrationToken: "crt_abcdef0123456789",
		EnvVars: []any{
			map[string]any{"name": "HTTP_PROXY", "value": "http://proxy.local:3128"},
			map[string]any{"name": "API_TOKEN", "valueFrom": map[string]any{
				"secretKeyRef": map[string]any{"name": "agent-env", "key": "token"},
			}},
		},
	})
	if err != nil {
		t.Fatalf("render manifest: %v", err)
	}
	for _, want := range []string{
		"- name: HTTP_PROXY\n              value: http://proxy.local:3128",
		"- name: API_TOKEN\n              valueFrom:\n                secretKeyRef:\n                  key: token\n                  name: agent-env",
	} {
		if !strings.Contains(manifest, want) {
			t.Errorf("manifest missing %q:\n%s", want, manifest)
		}
	}
	if _, err := renderAgentManifest(agentManifestOptions{
		ServerURL: "https://kcloude.example.com", Image: "kcloude-agent:dev",
		ClusterID: "c-0123456789abcdef", ClusterName: "prod", RegistrationToken: "crt_abcdef0123456789",
		EnvVars: []any{map[string]any{"name": "BAD-NAME", "value": "x"}},
	}); err == nil {
		t.Fatal("非法环境变量名应被拒绝")
	}
}
