package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html"
	"math/big"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	_ "github.com/go-sql-driver/mysql"
	"golang.org/x/crypto/bcrypt"

	"kcloude/kcloude-api/kitex_gen/security"
	authrpc "kcloude/kcloude-auth/internal/rpc"
	"kcloude/kcloude-common/config"
	kubeutil "kcloude/kcloude-common/k8s"
)

const providerE2EMySQLSchema = `
CREATE TABLE IF NOT EXISTS security_users (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uniq_user_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS security_auth_configs (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uniq_auth_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS security_global_role_bindings (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uniq_global_binding (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS security_cluster_role_template_bindings (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uniq_cluster_binding (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS security_project_role_template_bindings (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uniq_project_binding (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS security_projects (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS security_group_members (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uniq_group_member (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
`

type providerE2E struct {
	db  *sql.DB
	h   *server.Hertz
	rpc *authrpc.Handler
}

func setupProviderE2E(t *testing.T) *providerE2E {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("KCLOUDE_E2E_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("未设置 KCLOUDE_E2E_MYSQL_DSN，跳过认证 Provider 端到端测试")
	}
	t.Setenv("JWT_SECRET", "kcloude-provider-e2e-jwt-secret")
	t.Setenv("INTERNAL_TOKEN", "kcloude-provider-e2e-internal-token")
	t.Setenv("PUBLIC_URL", "http://127.0.0.1:8080")
	t.Setenv("ALLOW_PRIVATE_WEBHOOKS", "1")
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open e2e mysql: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatalf("ping e2e mysql: %v", err)
	}
	for _, statement := range strings.Split(providerE2EMySQLSchema, ";") {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("create e2e table: %v", err)
		}
	}
	for _, table := range []string{
		"security_group_members",
		"security_project_role_template_bindings",
		"security_cluster_role_template_bindings",
		"security_global_role_bindings",
		"security_projects",
		"security_auth_configs",
		"security_users",
	} {
		if _, err := db.Exec("DELETE FROM `" + table + "`"); err != nil {
			t.Fatalf("clean %s: %v", table, err)
		}
	}
	h := server.Default()
	startAuthProviderHTTP(h, db)
	startSAMLProviderHTTP(h, db)
	return &providerE2E{
		db: db,
		h:  h,
		rpc: &authrpc.Handler{
			DB:     db,
			Secret: config.JWTSecret(),
		},
	}
}

func (e *providerE2E) request(method, path string, body []byte, contentType string, headers map[string]string) *ut.ResponseRecorder {
	var requestBody *ut.Body
	if body != nil {
		requestBody = &ut.Body{Body: bytes.NewReader(body), Len: len(body)}
	}
	utHeaders := make([]ut.Header, 0, len(headers)+1)
	if contentType != "" {
		utHeaders = append(utHeaders, ut.Header{Key: "Content-Type", Value: contentType})
	}
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		utHeaders = append(utHeaders, ut.Header{Key: key, Value: headers[key]})
	}
	return ut.PerformRequest(e.h.Engine, method, path, requestBody, utHeaders...)
}

func (e *providerE2E) requestJSON(t *testing.T, method, path string, body any, headers map[string]string) *ut.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
	}
	return e.request(method, path, raw, "application/json", headers)
}

func (e *providerE2E) seedProviderConfig(t *testing.T, cfg map[string]any) map[string]any {
	t.Helper()
	cfg = cloneTestMap(cfg)
	secrets := map[string]string{}
	for _, key := range []string{"clientSecret", "bindPassword"} {
		if value, ok := cfg[key].(string); ok && strings.TrimSpace(value) != "" {
			secrets[key] = value
		}
		delete(cfg, key)
	}
	if len(secrets) > 0 {
		raw, _ := json.Marshal(secrets)
		enc, err := kubeutil.EncryptSecret(string(raw))
		if err != nil {
			t.Fatalf("encrypt provider secret: %v", err)
		}
		cfg["secretEnc"] = enc
	}
	if err := prepareAuthConfig(cfg); err != nil {
		t.Fatalf("prepare provider config %v: %v", cfg["name"], err)
	}
	raw, _ := json.Marshal(cfg)
	name := fmt.Sprint(cfg["name"])
	if _, err := e.db.Exec("INSERT INTO `security_auth_configs` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)", name, raw); err != nil {
		t.Fatalf("seed provider %s: %v", name, err)
	}
	return cfg
}

func cloneTestMap(src map[string]any) map[string]any {
	raw, _ := json.Marshal(src)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

func decodeEnvelope(t *testing.T, rec *ut.ResponseRecorder) (int, string, map[string]any) {
	t.Helper()
	var parsed struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode response %s: %v", rec.Body.String(), err)
	}
	return parsed.Code, parsed.Message, parsed.Data
}

func redirectToken(t *testing.T, rec *ut.ResponseRecorder) string {
	t.Helper()
	if rec.Code != 302 {
		t.Fatalf("expected redirect, got HTTP %d body=%s", rec.Code, rec.Body.String())
	}
	location := rec.Header().Get("Location")
	parsed, err := url.Parse(location)
	if err != nil {
		t.Fatalf("parse redirect %q: %v", location, err)
	}
	values, err := url.ParseQuery(parsed.Fragment)
	if err != nil {
		t.Fatalf("parse redirect fragment %q: %v", parsed.Fragment, err)
	}
	token := values.Get("token")
	if token == "" {
		t.Fatalf("redirect %q contains no token", location)
	}
	return token
}

func (e *providerE2E) verifyToken(t *testing.T, token, wantUsername string) {
	t.Helper()
	resp, err := e.rpc.VerifyToken(context.Background(), &security.VerifyRequest{Token: token})
	if err != nil {
		t.Fatalf("VerifyToken: %v", err)
	}
	if resp.Code != 0 || resp.User == nil {
		t.Fatalf("VerifyToken failed: code=%d message=%s", resp.Code, resp.Message)
	}
	if resp.User.Username != wantUsername {
		t.Fatalf("token username = %q, want %q", resp.User.Username, wantUsername)
	}
}

func (e *providerE2E) userData(t *testing.T, username string) map[string]any {
	t.Helper()
	var raw []byte
	if err := e.db.QueryRow("SELECT data FROM `security_users` WHERE name = ?", username).Scan(&raw); err != nil {
		t.Fatalf("load user %s: %v", username, err)
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("decode user %s: %v", username, err)
	}
	return data
}

func (e *providerE2E) groupsFor(provider, username string) []string {
	rows, err := e.db.Query(
		"SELECT data FROM `security_group_members` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.provider')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?",
		provider, username,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var raw []byte
		if rows.Scan(&raw) != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) == nil {
			if group := strings.TrimSpace(fmt.Sprint(data["groupName"])); group != "" && group != "<nil>" {
				out = append(out, group)
			}
		}
	}
	sort.Strings(out)
	return out
}

func assertGroups(t *testing.T, got, want []string) {
	t.Helper()
	sortedWant := append([]string(nil), want...)
	sort.Strings(sortedWant)
	if strings.Join(got, ",") != strings.Join(sortedWant, ",") {
		t.Fatalf("groups = %v, want %v", got, sortedWant)
	}
}

func newTestRSAIdentity(t *testing.T, commonName string) (*rsa.PrivateKey, *x509.Certificate, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	now := time.Now()
	template := x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.AddDate(1, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	return key, cert, certPEM
}

func b64URLRaw(value []byte) string {
	return base64.RawURLEncoding.EncodeToString(value)
}

func formBody(values url.Values) ([]byte, string) {
	return []byte(values.Encode()), "application/x-www-form-urlencoded"
}

func extractHTMLInput(document, name string) string {
	pattern := regexp.MustCompile(`name="` + regexp.QuoteMeta(name) + `"[^>]*value="([^"]+)"`)
	match := pattern.FindStringSubmatch(document)
	if len(match) < 2 {
		return ""
	}
	return html.UnescapeString(match[1])
}

func TestRancherProvidersEndToEndLocal(t *testing.T) {
	e := setupProviderE2E(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("Local-Pass-123"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user := map[string]any{
		"username": "local-user", "name": "Local User", "email": "local@example.com",
		"roles": []string{}, "clusters": "", "mfa": false, "status": "Active",
		"passwordHash": string(hash), "tokenVersion": 0, "authProvider": "local",
	}
	raw, _ := json.Marshal(user)
	if _, err := e.db.Exec("INSERT INTO `security_users` (name, data) VALUES (?, ?)", "local-user", raw); err != nil {
		t.Fatalf("seed local user: %v", err)
	}
	resp, err := e.rpc.Login(context.Background(), &security.LoginRequest{Username: "local-user", Password: "Local-Pass-123"})
	if err != nil {
		t.Fatalf("local login: %v", err)
	}
	if resp.Code != 0 || resp.Token == "" {
		t.Fatalf("local login failed: code=%d message=%s", resp.Code, resp.Message)
	}
	e.verifyToken(t, resp.Token, "local-user")
	bad, err := e.rpc.Login(context.Background(), &security.LoginRequest{Username: "local-user", Password: "wrong"})
	if err != nil || bad.Code == 0 {
		t.Fatalf("wrong local password should fail: response=%+v err=%v", bad, err)
	}
}
