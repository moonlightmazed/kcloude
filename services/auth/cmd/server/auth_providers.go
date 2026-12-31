package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-ldap/ldap/v3"
	"github.com/golang-jwt/jwt/v5"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-auth/internal/rbac"
	commonAuth "kcloude/kcloude-common/auth"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/netguard"
	"kcloude/kcloude-common/response"
)

type providerField struct {
	Name        string   `json:"name"`
	Label       string   `json:"label"`
	Type        string   `json:"type,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Secret      bool     `json:"secret,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Options     []string `json:"options,omitempty"`
}

type providerSpec struct {
	Name        string          `json:"name"`
	DisplayName string          `json:"displayName"`
	Mode        string          `json:"mode"`
	Description string          `json:"description,omitempty"`
	Fields      []providerField `json:"fields,omitempty"`
}

const (
	providerModeLocal  = "local"
	providerModeOAuth2 = "oauth2"
	providerModeOIDC   = "oidc"
	providerModeLDAP   = "ldap"
	providerModeSAML   = "saml"
)

var providerCatalog = []providerSpec{
	{Name: "local", DisplayName: "Local", Mode: providerModeLocal, Description: "本地用户名密码登录"},
	{Name: "github", DisplayName: "GitHub", Mode: providerModeOAuth2, Fields: oauthFields("https://github.com/login/oauth/authorize", "https://github.com/login/oauth/access_token", "https://api.github.com/user")},
	{Name: "googleoauth", DisplayName: "Google", Mode: providerModeOAuth2, Fields: oauthFields("https://accounts.google.com/o/oauth2/v2/auth", "https://oauth2.googleapis.com/token", "https://openidconnect.googleapis.com/v1/userinfo")},
	{Name: "azuread", DisplayName: "Azure AD / Entra ID", Mode: providerModeOAuth2, Fields: oauthFields("https://login.microsoftonline.com/common/oauth2/v2.0/authorize", "https://login.microsoftonline.com/common/oauth2/v2.0/token", "https://graph.microsoft.com/oidc/userinfo")},
	{Name: "activedirectory", DisplayName: "Active Directory", Mode: providerModeLDAP, Fields: ldapFields("activeDirectory")},
	{Name: "openldap", DisplayName: "OpenLDAP", Mode: providerModeLDAP, Fields: ldapFields("openLdap")},
	{Name: "freeipa", DisplayName: "FreeIPA", Mode: providerModeLDAP, Fields: ldapFields("freeIpa")},
	{Name: "ping", DisplayName: "PingFederate SAML", Mode: providerModeSAML, Fields: samlFields()},
	{Name: "adfs", DisplayName: "ADFS SAML", Mode: providerModeSAML, Fields: samlFields()},
	{Name: "keycloak", DisplayName: "Keycloak SAML", Mode: providerModeSAML, Fields: samlFields()},
	{Name: "okta", DisplayName: "Okta SAML", Mode: providerModeSAML, Fields: samlFields()},
	{Name: "shibboleth", DisplayName: "Shibboleth SAML", Mode: providerModeSAML, Fields: samlFields()},
	{Name: "oidc", DisplayName: "OIDC", Mode: providerModeOIDC, Fields: oidcFields()},
	{Name: "keycloakoidc", DisplayName: "Keycloak OIDC", Mode: providerModeOIDC, Fields: oidcFields()},
	{Name: "genericoidc", DisplayName: "Generic OIDC", Mode: providerModeOIDC, Fields: oidcFields()},
}

func oauthFields(authURL, tokenURL, userInfoURL string) []providerField {
	return []providerField{
		{Name: "authUrl", Label: "Authorization URL", Required: true, Placeholder: authURL},
		{Name: "tokenUrl", Label: "Token URL", Required: true, Placeholder: tokenURL},
		{Name: "userInfoUrl", Label: "UserInfo URL", Required: true, Placeholder: userInfoURL},
		{Name: "clientId", Label: "Client ID", Required: true},
		{Name: "clientSecret", Label: "Client Secret", Type: "password", Required: true, Secret: true},
		{Name: "scopes", Label: "Scopes", Placeholder: "openid email profile user:email read:org"},
	}
}

func oidcFields() []providerField {
	return []providerField{
		{Name: "issuerUrl", Label: "Issuer URL", Required: true, Placeholder: "https://idp.example.com/realms/main"},
		{Name: "clientId", Label: "Client ID", Required: true},
		{Name: "clientSecret", Label: "Client Secret", Type: "password", Required: true, Secret: true},
		{Name: "scopes", Label: "Scopes", Placeholder: "openid profile email groups"},
	}
}

func ldapFields(kind string) []providerField {
	filterDefault := "(uid={username})"
	groupFilter := "(member={username})"
	if kind == "activeDirectory" {
		filterDefault = "(sAMAccountName={username})"
		groupFilter = "(member={dn})"
	}
	return []providerField{
		{Name: "ldapUrl", Label: "LDAP URL", Required: true, Placeholder: "ldap://ldap.example.com:389"},
		{Name: "startTLS", Label: "StartTLS", Type: "switch"},
		{Name: "tlsSkipVerify", Label: "跳过 TLS 证书校验", Type: "switch"},
		{Name: "bindDN", Label: "Bind DN"},
		{Name: "bindPassword", Label: "Bind Password", Type: "password", Secret: true},
		{Name: "userSearchBase", Label: "User Search Base", Required: true, Placeholder: "ou=Users,dc=example,dc=com"},
		{Name: "userSearchFilter", Label: "User Search Filter", Placeholder: filterDefault},
		{Name: "groupSearchBase", Label: "Group Search Base"},
		{Name: "groupSearchFilter", Label: "Group Search Filter", Placeholder: groupFilter},
		{Name: "caCert", Label: "CA Certificate (PEM)", Type: "textarea"},
	}
}

func samlFields() []providerField {
	return []providerField{
		{Name: "idpMetadataUrl", Label: "IdP Metadata URL", Required: true, Placeholder: "https://idp.example.com/metadata"},
		{Name: "idpCert", Label: "IdP Certificate (PEM)", Type: "textarea"},
		{Name: "entityId", Label: "Entity ID"},
		{Name: "ssoUrl", Label: "SSO URL"},
		{Name: "logoutAllEnabled", Label: "启用 IdP 单点注销 (SLO)", Type: "switch"},
		{Name: "logoutAllForced", Label: "强制使用 IdP SLO", Type: "switch"},
	}
}

func providerSpecByName(name string) (providerSpec, bool) {
	for _, spec := range providerCatalog {
		if spec.Name == name {
			return spec, true
		}
	}
	return providerSpec{}, false
}

func init() {
	resources = append(resources, authConfigResource())
}

func authConfigResource() *crud.Resource {
	return &crud.Resource{
		Name:           "auth-configs",
		Table:          "security_auth_configs",
		NameField:      "name",
		Search:         []string{"name", "displayName", "mode", "type", "issuerUrl", "ldapUrl"},
		Filter:         []string{"mode", "type", "enabled"},
		Sort:           []string{"name", "displayName", "mode", "enabled"},
		Hidden:         []string{"secretEnc", "spKeyEnc"},
		IdentityFields: []string{"name"},
		BeforeWrite: func(body map[string]any) {
			secrets := map[string]string{}
			for _, key := range []string{"clientSecret", "bindPassword"} {
				if raw, ok := body[key]; ok {
					if value, _ := raw.(string); strings.TrimSpace(value) != "" {
						secrets[key] = value
					}
					delete(body, key)
				}
			}
			if len(secrets) > 0 {
				raw, _ := json.Marshal(secrets)
				if enc, err := kubeutil.EncryptSecret(string(raw)); err == nil {
					body["secretEnc"] = enc
				}
			}
		},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			return prepareAuthConfig(body)
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			if crud.TextField(current, "mode") == providerModeLocal {
				return fmt.Errorf("本地认证配置不可修改")
			}
			if v, has := body["name"]; has && crud.TextField(map[string]any{"v": v}, "v") != crud.TextField(current, "name") {
				return fmt.Errorf("认证 Provider 名称创建后不可修改")
			}
			merged := mergeMap(current, body)
			if err := prepareAuthConfig(merged); err != nil {
				return err
			}
			body["mode"] = merged["mode"]
			body["displayName"] = merged["displayName"]
			body["type"] = merged["type"]
			body["enabled"] = merged["enabled"]
			return nil
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			if crud.TextField(current, "name") == "local" {
				return fmt.Errorf("本地认证 Provider 不可删除")
			}
			return nil
		},
		Actions: map[string]crud.ActionFunc{
			"test": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				return testProviderConfig(ctx, a.Current)
			},
			"enable": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if _, err := testProviderConfig(ctx, a.Current); err != nil {
					return nil, err
				}
				a.Current["enabled"] = true
				a.Current["status"] = "Enabled"
				return a.Save(ctx)
			},
			"disable": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if crud.TextField(a.Current, "name") == "local" {
					return nil, fmt.Errorf("本地认证 Provider 不可停用")
				}
				a.Current["enabled"] = false
				a.Current["status"] = "Disabled"
				return a.Save(ctx)
			},
		},
	}
}

func prepareAuthConfig(body map[string]any) error {
	name := crud.TextField(body, "name")
	spec, ok := providerSpecByName(name)
	if !ok {
		return fmt.Errorf("不支持的认证 Provider: %s", name)
	}
	body["mode"] = spec.Mode
	body["type"] = spec.Mode
	if crud.TextField(body, "displayName") == "" {
		body["displayName"] = spec.DisplayName
	}
	if _, ok := body["enabled"]; !ok {
		body["enabled"] = spec.Mode == providerModeLocal
	}
	if spec.Mode == providerModeLocal {
		body["enabled"] = true
		body["status"] = "Enabled"
	}
	if spec.Mode == providerModeSAML {
		body["logoutAllSupported"] = true
		sloEnabled, _ := crud.Bool(body, "logoutAllEnabled")
		sloForced, _ := crud.Bool(body, "logoutAllForced")
		if sloForced && !sloEnabled {
			return fmt.Errorf("SAML Provider 启用强制 SLO 前必须先启用 logoutAllEnabled")
		}
	} else {
		body["logoutAllSupported"] = false
	}
	applyProviderDefaults(body)
	if enabled, _ := crud.Bool(body, "enabled"); enabled && spec.Mode != providerModeLocal {
		if err := validateProviderFields(spec, body); err != nil {
			return err
		}
	}
	return nil
}

func applyProviderDefaults(body map[string]any) {
	name := crud.TextField(body, "name")
	setIfEmpty := func(key, value string) {
		if crud.TextField(body, key) == "" {
			body[key] = value
		}
	}
	switch name {
	case "github":
		setIfEmpty("authUrl", "https://github.com/login/oauth/authorize")
		setIfEmpty("tokenUrl", "https://github.com/login/oauth/access_token")
		setIfEmpty("userInfoUrl", "https://api.github.com/user")
		setIfEmpty("scopes", "user:email read:org")
	case "googleoauth":
		setIfEmpty("authUrl", "https://accounts.google.com/o/oauth2/v2/auth")
		setIfEmpty("tokenUrl", "https://oauth2.googleapis.com/token")
		setIfEmpty("userInfoUrl", "https://openidconnect.googleapis.com/v1/userinfo")
		setIfEmpty("scopes", "openid email profile")
	case "azuread":
		setIfEmpty("authUrl", "https://login.microsoftonline.com/common/oauth2/v2.0/authorize")
		setIfEmpty("tokenUrl", "https://login.microsoftonline.com/common/oauth2/v2.0/token")
		setIfEmpty("userInfoUrl", "https://graph.microsoft.com/oidc/userinfo")
		setIfEmpty("scopes", "openid email profile")
	case "oidc", "keycloakoidc", "genericoidc":
		setIfEmpty("scopes", "openid profile email")
	case "activedirectory":
		setIfEmpty("userSearchFilter", "(sAMAccountName={username})")
		setIfEmpty("groupSearchFilter", "(member={dn})")
	case "openldap", "freeipa":
		setIfEmpty("userSearchFilter", "(uid={username})")
		setIfEmpty("groupSearchFilter", "(member={username})")
	}
}

func validateProviderFields(spec providerSpec, cfg map[string]any) error {
	for _, field := range spec.Fields {
		if !field.Required {
			continue
		}
		if field.Secret {
			if secretValue(cfg, field.Name) == "" {
				return fmt.Errorf("%s 缺少 %s", spec.DisplayName, field.Label)
			}
			continue
		}
		if crud.TextField(cfg, field.Name) == "" {
			return fmt.Errorf("%s 缺少 %s", spec.DisplayName, field.Label)
		}
	}
	if spec.Mode == providerModeOAuth2 || spec.Mode == providerModeOIDC {
		for _, key := range []string{"authUrl", "tokenUrl", "userInfoUrl"} {
			if value := crud.TextField(cfg, key); value != "" {
				if _, err := url.ParseRequestURI(value); err != nil {
					return fmt.Errorf("%s 格式无效: %s", key, value)
				}
			}
		}
	}
	return nil
}

func providerSecrets(cfg map[string]any) map[string]string {
	out := map[string]string{}
	if enc := crud.TextField(cfg, "secretEnc"); enc != "" {
		if plain, err := kubeutil.DecryptSecret(enc); err == nil {
			_ = json.Unmarshal([]byte(plain), &out)
		}
	}
	for _, key := range []string{"clientSecret", "bindPassword"} {
		if v := crud.TextField(cfg, key); v != "" {
			out[key] = v
		}
	}
	return out
}

func secretValue(cfg map[string]any, key string) string {
	return providerSecrets(cfg)[key]
}

func sanitizedProviderConfig(cfg map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range cfg {
		if k == "secretEnc" || k == "clientSecret" || k == "bindPassword" {
			continue
		}
		if k == "_id" || k == "id" || k == "name" {
			continue
		}
		out[k] = v
	}
	out["hasClientSecret"] = secretValue(cfg, "clientSecret") != ""
	out["hasBindPassword"] = secretValue(cfg, "bindPassword") != ""
	return out
}

func providerTestHTTP(ctx context.Context, rawURL string) (int, error) {
	if _, err := netguard.ValidateURL(ctx, rawURL); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := netguard.SafeHTTPClient(8 * time.Second).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 500 {
		return resp.StatusCode, fmt.Errorf("远端返回 HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func resolveOIDCDiscovery(ctx context.Context, cfg map[string]any) (map[string]any, error) {
	issuer := strings.TrimRight(crud.TextField(cfg, "issuerUrl"), "/")
	if issuer == "" {
		return cfg, nil
	}
	discoveryURL := issuer + "/.well-known/openid-configuration"
	if _, err := netguard.ValidateURL(ctx, discoveryURL); err != nil {
		return nil, fmt.Errorf("OIDC discovery 地址无效: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := netguard.SafeHTTPClient(8 * time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取 OIDC discovery 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("OIDC discovery 返回 HTTP %d", resp.StatusCode)
	}
	var doc map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("解析 OIDC discovery 失败: %w", err)
	}
	out := mergeMap(cfg, nil)
	for _, pair := range [][2]string{
		{"authUrl", "authorization_endpoint"},
		{"tokenUrl", "token_endpoint"},
		{"userInfoUrl", "userinfo_endpoint"},
		{"jwksUri", "jwks_uri"},
		{"oidcIssuer", "issuer"},
	} {
		if value := crud.TextField(doc, pair[1]); value != "" {
			out[pair[0]] = value
		}
	}
	return out, nil
}

func testProviderConfig(ctx context.Context, cfg map[string]any) (map[string]any, error) {
	spec, ok := providerSpecByName(crud.TextField(cfg, "name"))
	if !ok {
		return nil, fmt.Errorf("未知认证 Provider")
	}
	switch spec.Mode {
	case providerModeLocal:
		return map[string]any{"provider": spec.Name, "ok": true, "message": "本地认证可用"}, nil
	case providerModeOAuth2, providerModeOIDC:
		if err := validateProviderFields(spec, cfg); err != nil {
			return nil, err
		}
		resolved := cfg
		if spec.Mode == providerModeOIDC {
			var err error
			resolved, err = resolveOIDCDiscovery(ctx, cfg)
			if err != nil {
				return nil, err
			}
			if err := validateProviderFields(spec, resolved); err != nil {
				return nil, err
			}
		}
		status := 0
		var err error
		for _, key := range []string{"userInfoUrl", "tokenUrl", "authUrl"} {
			status, err = providerTestHTTP(ctx, crud.TextField(resolved, key))
			if err == nil {
				break
			}
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"provider": spec.Name, "ok": true, "httpStatus": status, "message": "认证端点可达"}, nil
	case providerModeLDAP:
		info, err := testLDAPConfig(ctx, cfg)
		if err != nil {
			return nil, err
		}
		return info, nil
	case providerModeSAML:
		metadataURL := crud.TextField(cfg, "idpMetadataUrl")
		if metadataURL == "" {
			return nil, fmt.Errorf("缺少 IdP Metadata URL")
		}
		status, err := providerTestHTTP(ctx, metadataURL)
		if err != nil {
			return nil, err
		}
		if crud.TextField(cfg, "idpCert") != "" {
			if _, err := parseCertificatePEM(crud.TextField(cfg, "idpCert")); err != nil {
				return nil, fmt.Errorf("IdP 证书无效: %w", err)
			}
		}
		return map[string]any{"provider": spec.Name, "ok": true, "httpStatus": status, "message": "SAML Metadata 可达"}, nil
	default:
		return nil, fmt.Errorf("不支持的 Provider 类型: %s", spec.Mode)
	}
}

func parseCertificatePEM(raw string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(raw)))
	if block == nil {
		return nil, fmt.Errorf("未找到 PEM 证书块")
	}
	return x509.ParseCertificate(block.Bytes)
}

func ldapTLSConfig(cfg map[string]any) *tls.Config {
	skip, _ := crud.Bool(cfg, "tlsSkipVerify")
	tlsConfig := &tls.Config{InsecureSkipVerify: skip, MinVersion: tls.VersionTLS12}
	if raw := crud.TextField(cfg, "caCert"); raw != "" {
		if cert, err := parseCertificatePEM(raw); err == nil {
			pool := x509.NewCertPool()
			pool.AddCert(cert)
			tlsConfig.RootCAs = pool
		}
	}
	return tlsConfig
}

func dialLDAP(cfg map[string]any) (*ldap.Conn, error) {
	addr := crud.TextField(cfg, "ldapUrl")
	if addr == "" {
		return nil, fmt.Errorf("缺少 ldapUrl")
	}
	conn, err := ldap.DialURL(addr, ldap.DialWithTLSConfig(ldapTLSConfig(cfg)))
	if err != nil {
		return nil, fmt.Errorf("连接 LDAP 失败: %w", err)
	}
	if startTLS, _ := crud.Bool(cfg, "startTLS"); startTLS {
		if err := conn.StartTLS(ldapTLSConfig(cfg)); err != nil {
			conn.Close()
			return nil, fmt.Errorf("LDAP StartTLS 失败: %w", err)
		}
	}
	bindDN := crud.TextField(cfg, "bindDN")
	bindPassword := secretValue(cfg, "bindPassword")
	if bindDN != "" {
		if err := conn.Bind(bindDN, bindPassword); err != nil {
			conn.Close()
			return nil, fmt.Errorf("LDAP 服务账号绑定失败: %w", err)
		}
	}
	return conn, nil
}

func testLDAPConfig(ctx context.Context, cfg map[string]any) (map[string]any, error) {
	conn, err := dialLDAP(cfg)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	base := crud.TextField(cfg, "userSearchBase")
	filter := strings.TrimSpace(crud.TextField(cfg, "userSearchFilter"))
	if filter == "" {
		filter = "(uid={username})"
	}
	filter = strings.NewReplacer("{username}", "*", "%s", "*", "{dn}", "*").Replace(filter)
	if base != "" {
		_, err = conn.Search(ldap.NewSearchRequest(base, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 1, 3, false, filter, []string{"dn"}, nil))
		if err != nil {
			return nil, fmt.Errorf("LDAP 搜索测试失败: %w", err)
		}
	}
	return map[string]any{"provider": crud.TextField(cfg, "name"), "ok": true, "message": "LDAP 连接与绑定成功"}, nil
}

func ensureDefaultAuthConfigs(ctx context.Context, conn *sql.DB) error {
	var count int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `security_auth_configs` WHERE name = 'local'").Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	body := map[string]any{
		"name":        "local",
		"displayName": "Local",
		"mode":        providerModeLocal,
		"type":        providerModeLocal,
		"enabled":     true,
		"status":      "Enabled",
	}
	raw, _ := json.Marshal(body)
	_, err := conn.ExecContext(ctx, "INSERT INTO `security_auth_configs` (name, data) VALUES ('local', ?)", raw)
	return err
}

func loadProviderConfig(ctx context.Context, conn *sql.DB, name string) (map[string]any, error) {
	var raw []byte
	err := conn.QueryRowContext(ctx, "SELECT data FROM `security_auth_configs` WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&raw)
	if err != nil {
		return nil, err
	}
	cfg := map[string]any{}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	if crud.TextField(cfg, "mode") == providerModeOIDC {
		resolved, err := resolveOIDCDiscovery(ctx, cfg)
		if err != nil {
			return nil, err
		}
		return resolved, nil
	}
	return cfg, nil
}

func loadEnabledProvider(ctx context.Context, conn *sql.DB, name string) (map[string]any, error) {
	cfg, err := loadProviderConfig(ctx, conn, name)
	if err != nil {
		return nil, err
	}
	enabled, _ := crud.Bool(cfg, "enabled")
	if !enabled {
		return nil, fmt.Errorf("认证 Provider %s 未启用", name)
	}
	return cfg, nil
}

var (
	providerStatesMu sync.Mutex
	providerStates   = map[string]providerState{}
)

type providerState struct {
	Provider    string
	Nonce       string
	RedirectURI string
	RequestID   string
	ExpiresAt   time.Time
}

func createProviderState(provider, nonce, redirectURI string) string {
	buf := make([]byte, 24)
	_, _ = rand.Read(buf)
	state := hex.EncodeToString(buf)
	now := time.Now()
	providerStatesMu.Lock()
	for k, v := range providerStates {
		if now.After(v.ExpiresAt) {
			delete(providerStates, k)
		}
	}
	providerStates[state] = providerState{Provider: provider, Nonce: nonce, RedirectURI: redirectURI, ExpiresAt: now.Add(10 * time.Minute)}
	providerStatesMu.Unlock()
	return state
}

func consumeProviderState(state string) (providerState, bool) {
	providerStatesMu.Lock()
	defer providerStatesMu.Unlock()
	v, ok := providerStates[state]
	if ok {
		delete(providerStates, state)
	}
	if !ok || time.Now().After(v.ExpiresAt) {
		return providerState{}, false
	}
	return v, true
}

func publicBaseURL() string {
	return strings.TrimRight(config.Get("PUBLIC_URL", "http://127.0.0.1:8080"), "/")
}

func providerRedirectURI(provider string) string {
	return publicBaseURL() + "/api/auth/oauth/" + url.PathEscape(provider) + "/callback"
}

func startAuthProviderHTTP(h *server.Hertz, conn *sql.DB) {
	h.GET("/api/auth/providers", func(ctx context.Context, c *app.RequestContext) {
		rows, err := queryDataRows(ctx, conn, "security_auth_configs", "")
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取认证 Provider 失败")
			return
		}
		out := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			enabled, _ := crud.Bool(row, "enabled")
			mode := crud.TextField(row, "mode")
			if !enabled || mode == providerModeLocal {
				continue
			}
			out = append(out, map[string]any{
				"name":        crud.TextField(row, "name"),
				"displayName": crud.TextField(row, "displayName"),
				"mode":        mode,
				"loginPath":   loginPathForMode(crud.TextField(row, "name"), mode),
			})
		}
		sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]["name"]) < fmt.Sprint(out[j]["name"]) })
		response.OK(c, map[string]any{"local": true, "providers": out})
	})
	h.GET("/api/auth/providers/catalog", func(ctx context.Context, c *app.RequestContext) {
		response.OK(c, providerCatalog)
	})
	h.GET("/api/auth/oauth/:provider/start", func(ctx context.Context, c *app.RequestContext) {
		provider := string(c.Param("provider"))
		cfg, err := loadEnabledProvider(ctx, conn, provider)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		mode := crud.TextField(cfg, "mode")
		if mode != providerModeOAuth2 && mode != providerModeOIDC {
			response.Fail(c, http.StatusBadRequest, "该 Provider 不使用 OAuth2/OIDC 登录流程")
			return
		}
		authURL := crud.TextField(cfg, "authUrl")
		if authURL == "" {
			response.Fail(c, http.StatusBadRequest, "Provider 缺少 authUrl")
			return
		}
		nonceBytes := make([]byte, 16)
		_, _ = rand.Read(nonceBytes)
		nonce := hex.EncodeToString(nonceBytes)
		redirectURI := providerRedirectURI(provider)
		state := createProviderState(provider, nonce, redirectURI)
		u, err := url.Parse(authURL)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "authUrl 格式无效")
			return
		}
		q := u.Query()
		q.Set("client_id", crud.TextField(cfg, "clientId"))
		q.Set("redirect_uri", redirectURI)
		q.Set("response_type", "code")
		q.Set("state", state)
		if mode == providerModeOIDC {
			q.Set("scope", defaultScopes(crud.TextField(cfg, "scopes"), "openid profile email"))
			q.Set("nonce", nonce)
		} else {
			q.Set("scope", defaultScopes(crud.TextField(cfg, "scopes"), "user:email read:org"))
		}
		u.RawQuery = q.Encode()
		c.Response.Header.Set("Location", u.String())
		c.String(http.StatusFound, "")
	})
	h.GET("/api/auth/oauth/:provider/callback", func(ctx context.Context, c *app.RequestContext) {
		provider := string(c.Param("provider"))
		stateRaw := strings.TrimSpace(string(c.Query("state")))
		if providerErr := strings.TrimSpace(string(c.Query("error"))); providerErr != "" {
			redirectLoginError(c, providerErr+" "+string(c.Query("error_description")))
			return
		}
		state, ok := consumeProviderState(stateRaw)
		if !ok || state.Provider != provider {
			redirectLoginError(c, "登录 state 无效或已过期")
			return
		}
		if errMsg := authenticateOAuthCallback(ctx, conn, provider, state, string(c.Query("code")), c); errMsg != "" {
			redirectLoginError(c, errMsg)
		}
	})
	h.GET("/internal/auth/principals/search", func(ctx context.Context, c *app.RequestContext) {
		provider := strings.TrimSpace(string(c.Query("provider")))
		keyword := strings.TrimSpace(string(c.Query("keyword")))
		principalType := strings.TrimSpace(string(c.Query("type")))
		limit := 20
		if raw := string(c.Query("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
				limit = n
			}
		}
		out, err := searchPrincipals(ctx, conn, provider, keyword, principalType, limit)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "搜索 Principal 失败")
			return
		}
		response.OK(c, out)
	})
	h.POST("/internal/auth/groups/refresh", func(ctx context.Context, c *app.RequestContext) {
		body := map[string]any{}
		rawBody, _ := c.Body()
		if len(rawBody) > 0 {
			if err := json.Unmarshal(rawBody, &body); err != nil {
				response.Fail(c, http.StatusBadRequest, "请求体格式错误")
				return
			}
		}
		provider := crud.TextField(body, "provider")
		username := crud.TextField(body, "username")
		if username == "" {
			response.Fail(c, http.StatusBadRequest, "username 不能为空")
			return
		}
		groups, err := refreshProviderGroups(ctx, conn, provider, username)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		response.OK(c, map[string]any{"groups": groups})
	})
	h.POST("/api/auth/providers/:provider/refresh", func(ctx context.Context, c *app.RequestContext) {
		provider := string(c.Param("provider"))
		body := map[string]any{}
		rawBody, _ := c.Body()
		if len(rawBody) > 0 {
			if err := json.Unmarshal(rawBody, &body); err != nil {
				response.Fail(c, http.StatusBadRequest, "请求体格式错误")
				return
			}
		}
		username := crud.TextField(body, "username")
		if username == "" {
			username = strings.TrimSpace(string(c.GetHeader("X-Auth-User")))
		}
		if username == "" {
			response.Fail(c, http.StatusBadRequest, "username 不能为空")
			return
		}
		groups, err := refreshProviderGroups(ctx, conn, provider, username)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		response.OK(c, map[string]any{"provider": provider, "username": username, "groups": groups})
	})
	h.POST("/api/auth/providers/:provider/logout", func(ctx context.Context, c *app.RequestContext) {
		username := strings.TrimSpace(string(c.GetHeader("X-Auth-User")))
		if username == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		provider := string(c.Param("provider"))
		body := map[string]any{}
		rawBody, _ := c.Body()
		if len(rawBody) > 0 && json.Unmarshal(rawBody, &body) != nil {
			response.Fail(c, http.StatusBadRequest, "请求体格式错误")
			return
		}
		result, err := completeProviderLogout(ctx, conn, provider, username, crud.TextField(body, "finalRedirectUrl"))
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		response.OK(c, result)
	})
	h.POST("/api/auth/ldap/login", func(ctx context.Context, c *app.RequestContext) {
		body := map[string]any{}
		rawBody, _ := c.Body()
		if err := json.Unmarshal(rawBody, &body); err != nil {
			response.Fail(c, http.StatusBadRequest, "请求体格式错误")
			return
		}
		provider := crud.TextField(body, "provider")
		username := crud.TextField(body, "username")
		password := crud.TextField(body, "password")
		if provider == "" || username == "" || password == "" {
			response.Fail(c, http.StatusBadRequest, "provider、username、password 不能为空")
			return
		}
		result, err := authenticateLDAPUser(ctx, conn, provider, username, password)
		if err != nil {
			response.Fail(c, http.StatusUnauthorized, err.Error())
			return
		}
		response.OK(c, result)
	})
}

func startAuthProviderRefreshLoop(conn *sql.DB) {
	interval := 30 * time.Minute
	if raw := strings.TrimSpace(config.Get("AUTH_REFRESH_INTERVAL", "")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d >= time.Minute {
			interval = d
		} else {
			logger.Printf("[auth] AUTH_REFRESH_INTERVAL 无效，使用默认 30m: %v", err)
		}
	}
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			if err := refreshExternalProviderUsers(ctx, conn); err != nil {
				logger.Printf("[auth] 外部用户组周期刷新失败: %v", err)
			}
			cancel()
			time.Sleep(interval)
		}
	}()
	logger.Printf("[auth] 外部用户组周期刷新已启动，间隔 %s", interval)
}

func refreshExternalProviderUsers(ctx context.Context, conn *sql.DB) error {
	configs, err := queryDataRows(ctx, conn, "security_auth_configs", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.mode')) IN ('ldap','oauth2','oidc') AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.enabled')) = true")
	if err != nil {
		return err
	}
	for _, cfg := range configs {
		provider := crud.TextField(cfg, "name")
		users, err := queryDataRows(ctx, conn, "security_users", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.authProvider')) = ?", provider)
		if err != nil {
			continue
		}
		for _, user := range users {
			username := crud.TextField(user, "username")
			if username == "" {
				continue
			}
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			if _, err := refreshProviderGroups(ctx, conn, provider, username); err != nil {
				logger.Printf("[auth] 刷新外部用户组失败 %s: %v", username, err)
			}
			cancel()
		}
	}
	return nil
}

func loginPathForMode(provider, mode string) string {
	if mode == providerModeLDAP {
		return "/api/auth/ldap/login"
	}
	if mode == providerModeSAML {
		return "/api/auth/saml/" + url.PathEscape(provider) + "/start"
	}
	return "/api/auth/oauth/" + url.PathEscape(provider) + "/start"
}

func defaultScopes(raw, fallback string) string {
	if strings.TrimSpace(raw) == "" {
		return fallback
	}
	return strings.TrimSpace(raw)
}

func redirectLoginError(c *app.RequestContext, message string) {
	target := publicBaseURL() + "/login#error=" + url.QueryEscape(message)
	c.Response.Header.Set("Location", target)
	c.String(http.StatusFound, "")
}

func authenticateOAuthCallback(ctx context.Context, conn *sql.DB, provider string, state providerState, code string, c *app.RequestContext) string {
	if strings.TrimSpace(code) == "" {
		return "缺少授权码 code"
	}
	cfg, err := loadEnabledProvider(ctx, conn, provider)
	if err != nil {
		return err.Error()
	}
	token, idToken, err := exchangeOAuthCode(ctx, cfg, code, state.RedirectURI)
	if err != nil {
		return err.Error()
	}
	if crud.TextField(cfg, "mode") == providerModeOIDC && idToken != "" {
		if err := verifyOIDCIDToken(ctx, cfg, idToken, state.Nonce); err != nil {
			return "OIDC ID Token 校验失败: " + err.Error()
		}
	}
	userInfo, err := fetchOAuthUserInfo(ctx, cfg, token)
	if err != nil {
		return err.Error()
	}
	loginName := firstText(userInfo, "preferred_username", "login", "username", "email", "sub", "id")
	if loginName == "" {
		return "身份提供方未返回可用的用户名"
	}
	displayName := firstText(userInfo, "name", "displayName", "login", "preferred_username", "email", loginName)
	email := firstText(userInfo, "email", "mail")
	groups := extractGroups(userInfo)
	result, err := issueExternalLoginToken(ctx, conn, provider, loginName, displayName, email, groups, token)
	if err != nil {
		return err.Error()
	}
	tokenText := crud.TextField(result, "token")
	target := publicBaseURL() + "/login#token=" + url.QueryEscape(tokenText)
	c.Response.Header.Set("Location", target)
	c.String(http.StatusFound, "")
	return ""
}

func exchangeOAuthCode(ctx context.Context, cfg map[string]any, code, redirectURI string) (string, string, error) {
	tokenURL := crud.TextField(cfg, "tokenUrl")
	if _, err := netguard.ValidateURL(ctx, tokenURL); err != nil {
		return "", "", fmt.Errorf("tokenUrl 无效: %w", err)
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", crud.TextField(cfg, "clientId"))
	if secret := secretValue(cfg, "clientSecret"); secret != "" {
		form.Set("client_secret", secret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := netguard.SafeHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return "", "", fmt.Errorf("交换 OAuth 授权码失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("Token 端点返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", "", fmt.Errorf("解析 Token 响应失败: %w", err)
	}
	access := firstText(parsed, "access_token")
	if access == "" {
		return "", "", fmt.Errorf("Token 响应缺少 access_token")
	}
	return access, firstText(parsed, "id_token"), nil
}

func fetchOAuthUserInfo(ctx context.Context, cfg map[string]any, accessToken string) (map[string]any, error) {
	userInfoURL := crud.TextField(cfg, "userInfoUrl")
	if _, err := netguard.ValidateURL(ctx, userInfoURL); err != nil {
		return nil, fmt.Errorf("userInfoUrl 无效: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := netguard.SafeHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取用户信息失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("UserInfo 端点返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析用户信息失败: %w", err)
	}
	return out, nil
}

func verifyOIDCIDToken(ctx context.Context, cfg map[string]any, rawToken, nonce string) error {
	jwksURI := crud.TextField(cfg, "jwksUri")
	if jwksURI == "" {
		return fmt.Errorf("缺少 jwksUri")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return err
	}
	resp, err := netguard.SafeHTTPClient(8 * time.Second).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var jwks struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&jwks); err != nil {
		return err
	}
	clientID := crud.TextField(cfg, "clientId")
	parsed, err := jwt.Parse(rawToken, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		for _, key := range jwks.Keys {
			if key.Kty != "RSA" || (kid != "" && key.Kid != kid) {
				continue
			}
			nBytes, err := base64.RawURLEncoding.DecodeString(key.N)
			if err != nil {
				return nil, err
			}
			eBytes, err := base64.RawURLEncoding.DecodeString(key.E)
			if err != nil {
				return nil, err
			}
			e := 0
			for _, b := range eBytes {
				e = e<<8 + int(b)
			}
			return &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e}, nil
		}
		return nil, fmt.Errorf("未找到匹配的 JWKS 公钥")
	}, jwt.WithAudience(clientID))
	if err != nil || !parsed.Valid {
		return fmt.Errorf("签名或 audience 无效")
	}
	claims, ok := parsed.Claims.(jwt.MapClaims)
	if !ok {
		return fmt.Errorf("claims 格式无效")
	}
	if expectedIssuer := crud.TextField(cfg, "oidcIssuer"); expectedIssuer != "" {
		if iss := fmt.Sprint(claims["iss"]); iss != expectedIssuer {
			return fmt.Errorf("issuer 不匹配")
		}
	}
	if nonce != "" && fmt.Sprint(claims["nonce"]) != nonce {
		return fmt.Errorf("nonce 不匹配")
	}
	return nil
}

func authenticateLDAPUser(ctx context.Context, conn *sql.DB, provider, username, password string) (map[string]any, error) {
	cfg, err := loadEnabledProvider(ctx, conn, provider)
	if err != nil {
		return nil, err
	}
	if crud.TextField(cfg, "mode") != providerModeLDAP {
		return nil, fmt.Errorf("Provider %s 不是 LDAP/AD 类型", provider)
	}
	ldapConn, err := dialLDAP(cfg)
	if err != nil {
		return nil, err
	}
	defer ldapConn.Close()
	base := crud.TextField(cfg, "userSearchBase")
	filter := crud.TextField(cfg, "userSearchFilter")
	if filter == "" {
		filter = "(uid={username})"
	}
	escaped := ldap.EscapeFilter(username)
	filter = strings.NewReplacer("{username}", escaped, "%s", escaped).Replace(filter)
	attributes := []string{"dn", "mail", "displayName", "cn", "uid", "sAMAccountName", "memberOf"}
	entries, err := ldapConn.Search(ldap.NewSearchRequest(base, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 2, 5, false, filter, attributes, nil))
	if err != nil {
		return nil, fmt.Errorf("LDAP 用户搜索失败: %w", err)
	}
	if len(entries.Entries) == 0 {
		return nil, fmt.Errorf("LDAP 用户不存在")
	}
	entry := entries.Entries[0]
	if err := ldapConn.Bind(entry.DN, password); err != nil {
		return nil, fmt.Errorf("LDAP 用户认证失败")
	}
	loginName := firstNonEmpty(entry.GetAttributeValue("uid"), entry.GetAttributeValue("sAMAccountName"), username)
	displayName := firstNonEmpty(entry.GetAttributeValue("displayName"), entry.GetAttributeValue("cn"), loginName)
	email := entry.GetAttributeValue("mail")
	groups := entry.GetAttributeValues("memberOf")
	if len(groups) == 0 {
		groups = searchLDAPGroups(cfg, entry.DN, username)
	}
	return issueExternalLoginToken(ctx, conn, provider, loginName, displayName, email, groups, "")
}

func searchLDAPGroups(cfg map[string]any, dn, username string) []string {
	base := crud.TextField(cfg, "groupSearchBase")
	filter := crud.TextField(cfg, "groupSearchFilter")
	if base == "" || filter == "" {
		return nil
	}
	conn, err := dialLDAP(cfg)
	if err != nil {
		return nil
	}
	defer conn.Close()
	filter = strings.NewReplacer("{dn}", ldap.EscapeFilter(dn), "{username}", ldap.EscapeFilter(username)).Replace(filter)
	entries, err := conn.Search(ldap.NewSearchRequest(base, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 100, 10, false, filter, []string{"dn", "cn"}, nil))
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries.Entries))
	for _, entry := range entries.Entries {
		out = append(out, firstNonEmpty(entry.GetAttributeValue("cn"), entry.DN))
	}
	return out
}

func issueExternalLoginToken(ctx context.Context, conn *sql.DB, provider, loginName, displayName, email string, groups []string, providerAccessToken string) (map[string]any, error) {
	username := provider + ":" + loginName
	id, existing, err := lookupUserProfile(ctx, conn, username)
	if err != nil {
		return nil, err
	}
	now := time.Now().Format("2006-01-02 15:04:05")
	record := existing
	if record == nil {
		record = map[string]any{
			"username":     username,
			"name":         displayName,
			"email":        email,
			"roles":        []string{},
			"clusters":     "",
			"mfa":          false,
			"status":       "Active",
			"tokenVersion": 0,
			"authProvider": provider,
			"loginName":    loginName,
		}
	}
	if crud.TextField(record, "status") == "Disabled" {
		return nil, fmt.Errorf("账号已被禁用")
	}
	record["name"] = firstNonEmpty(displayName, crud.TextField(record, "name"), username)
	if email != "" {
		record["email"] = email
	}
	record["status"] = "Active"
	record["lastLogin"] = now
	record["authProvider"] = provider
	record["loginName"] = loginName
	if providerAccessToken != "" {
		if enc, err := kubeutil.EncryptSecret(providerAccessToken); err == nil {
			record["providerAccessTokenEnc"] = enc
		}
	} else {
		delete(record, "providerAccessTokenEnc")
	}
	raw, _ := json.Marshal(record)
	if id == 0 {
		_, err = conn.ExecContext(ctx, "INSERT INTO `security_users` (name, data) VALUES (?, ?)", username, raw)
	} else {
		_, err = conn.ExecContext(ctx, "UPDATE `security_users` SET data = ? WHERE id = ?", raw, id)
	}
	if err != nil {
		return nil, fmt.Errorf("保存外部用户失败: %w", err)
	}
	if err := rbac.EnsureGlobalBinding(ctx, conn, "user", username, ""); err != nil {
		return nil, err
	}
	if err := replaceProviderGroupMemberships(ctx, conn, provider, username, groups); err != nil {
		return nil, err
	}
	if err := upsertUserAttributes(ctx, conn, username, groups, nil); err != nil {
		logger.Printf("[auth] 更新外部用户 %s 属性失败: %v", username, err)
	}
	identity, err := rbac.EffectiveIdentity(ctx, conn, username, nil, "")
	if err != nil {
		return nil, err
	}
	ttl := sessionTTL(ctx)
	token, err := commonAuth.Sign(config.JWTSecret(), commonAuth.Claims{
		Username:     username,
		Name:         crud.TextField(record, "name"),
		Email:        crud.TextField(record, "email"),
		Roles:        identity.Roles,
		Clusters:     identity.Clusters,
		MFA:          false,
		Status:       "Active",
		TokenVersion: asInt(record["tokenVersion"]),
	}, ttl)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"token": token,
		"user": map[string]any{
			"username":     username,
			"name":         crud.TextField(record, "name"),
			"email":        crud.TextField(record, "email"),
			"roles":        identity.Roles,
			"clusters":     identity.Clusters,
			"mfa":          false,
			"status":       "Active",
			"authProvider": provider,
			"loginName":    loginName,
		},
	}, nil
}

func firstText(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if v := crud.TextField(m, key); v != "" && v != "<nil>" {
			return v
		}
	}
	return ""
}

func asInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case string:
		var out int
		_, _ = fmt.Sscan(strings.TrimSpace(n), &out)
		return out
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func extractGroups(userInfo map[string]any) []string {
	out := []string{}
	for _, key := range []string{"groups", "roles"} {
		raw, ok := userInfo[key]
		if !ok {
			continue
		}
		switch list := raw.(type) {
		case []any:
			for _, item := range list {
				if s := strings.TrimSpace(fmt.Sprint(item)); s != "" && s != "<nil>" {
					out = append(out, s)
				}
			}
		case []string:
			out = append(out, list...)
		}
	}
	return out
}

var _ = middleware.HeaderAuthUser
var _ = logger.Printf

func searchPrincipals(ctx context.Context, conn *sql.DB, provider, keyword, principalType string, limit int) ([]map[string]any, error) {
	if strings.TrimSpace(keyword) == "" && strings.TrimSpace(provider) == "" {
		return nil, fmt.Errorf("provider 或 keyword 至少填写一个")
	}
	rows, err := queryDataRows(ctx, conn, "security_principals", "")
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(keyword)
	out := make([]map[string]any, 0)
	for _, row := range rows {
		rowProvider := crud.TextField(row, "provider")
		if provider != "" && rowProvider != provider {
			continue
		}
		rowType := crud.TextField(row, "principalType")
		if principalType != "" && rowType != principalType {
			continue
		}
		haystack := strings.ToLower(strings.Join([]string{
			crud.TextField(row, "principalId"),
			crud.TextField(row, "loginName"),
			crud.TextField(row, "displayName"),
			crud.TextField(row, "email"),
		}, " "))
		if needle != "" && !strings.Contains(haystack, needle) {
			continue
		}
		out = append(out, row)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// refreshProviderGroups re-resolves external groups for one user using LDAP
// binding/search or the encrypted Provider access token saved at OAuth login.
func refreshProviderGroups(ctx context.Context, conn *sql.DB, provider, username string) ([]string, error) {
	suffix := username
	if i := strings.LastIndex(username, ":"); i >= 0 {
		suffix = username[i+1:]
	}
	rows, err := queryDataRows(ctx, conn, "security_users", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = ? LIMIT 1", username)
	if err != nil || len(rows) == 0 {
		return nil, fmt.Errorf("用户不存在")
	}
	user := rows[0]
	if provider == "" {
		provider = crud.TextField(user, "authProvider")
	}
	if provider == "" || provider == "local" {
		return nil, fmt.Errorf("本地用户没有可刷新的外部组")
	}
	cfg, err := loadEnabledProvider(ctx, conn, provider)
	if err != nil {
		return nil, err
	}
	mode := crud.TextField(cfg, "mode")
	var groups []string
	switch mode {
	case providerModeLDAP:
		groups, err = fetchLDAPProviderGroups(ctx, cfg, suffix)
	case providerModeOAuth2, providerModeOIDC:
		encryptedToken := crud.TextField(user, "providerAccessTokenEnc")
		if encryptedToken == "" {
			return nil, fmt.Errorf("Provider %s 缺少访问令牌，请重新登录后再刷新", provider)
		}
		accessToken, err := kubeutil.DecryptSecret(encryptedToken)
		if err != nil {
			return nil, fmt.Errorf("解密 Provider 访问令牌失败")
		}
		userInfo, err := fetchOAuthUserInfo(ctx, cfg, accessToken)
		if err != nil {
			return nil, err
		}
		groups = extractGroups(userInfo)
	default:
		return nil, fmt.Errorf("Provider %s 不支持服务端组刷新", provider)
	}
	if err != nil {
		return nil, err
	}
	if err := replaceProviderGroupMemberships(ctx, conn, provider, username, groups); err != nil {
		return nil, err
	}
	if err := upsertUserAttributes(ctx, conn, username, groups, nil); err != nil {
		logger.Printf("[auth] 更新用户 %s 属性失败: %v", username, err)
	}
	return groups, nil
}

func fetchLDAPProviderGroups(ctx context.Context, cfg map[string]any, suffix string) ([]string, error) {
	ldapConn, err := dialLDAP(cfg)
	if err != nil {
		return nil, err
	}
	defer ldapConn.Close()
	base := crud.TextField(cfg, "userSearchBase")
	filter := crud.TextField(cfg, "userSearchFilter")
	if filter == "" {
		filter = "(uid={username})"
	}
	escaped := ldap.EscapeFilter(suffix)
	filter = strings.NewReplacer("{username}", escaped, "%s", escaped).Replace(filter)
	entries, err := ldapConn.Search(ldap.NewSearchRequest(base, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 1, 5, false, filter, []string{"dn"}, nil))
	if err != nil {
		return nil, fmt.Errorf("LDAP 用户搜索失败: %w", err)
	}
	if len(entries.Entries) == 0 {
		return nil, fmt.Errorf("LDAP 用户不存在")
	}
	entry := entries.Entries[0]
	groups := entry.GetAttributeValues("memberOf")
	if len(groups) == 0 {
		groups = searchLDAPGroups(cfg, entry.DN, suffix)
	}
	return groups, nil
}

func replaceProviderGroupMemberships(ctx context.Context, conn *sql.DB, provider, username string, groups []string) error {
	if _, err := conn.ExecContext(ctx,
		"DELETE FROM `security_group_members` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.provider')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?",
		provider, username,
	); err != nil {
		return err
	}
	for _, group := range groups {
		if group = strings.TrimSpace(group); group != "" {
			if err := rbac.EnsureGroupMembership(ctx, conn, provider, group, username); err != nil {
				return err
			}
		}
	}
	return nil
}
