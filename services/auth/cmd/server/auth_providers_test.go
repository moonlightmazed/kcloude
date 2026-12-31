package main

import (
	"net/url"
	"strings"
	"testing"

	"github.com/crewjam/saml"

	"kcloude/kcloude-common/crud"
)

func TestProviderCatalogCoversRancherV211Providers(t *testing.T) {
	expected := []string{
		"local", "github", "googleoauth", "azuread", "activedirectory", "openldap", "freeipa",
		"ping", "adfs", "keycloak", "okta", "shibboleth", "oidc", "keycloakoidc", "genericoidc",
	}
	if len(providerCatalog) < len(expected) {
		t.Fatalf("Provider 目录只有 %d 项", len(providerCatalog))
	}
	for _, name := range expected {
		if _, ok := providerSpecByName(name); !ok {
			t.Errorf("缺少 Provider %s", name)
		}
	}
}

func TestPrepareAuthConfigAppliesDefaults(t *testing.T) {
	body := map[string]any{
		"name":         "github",
		"clientId":     "cid",
		"clientSecret": "csecret",
		"enabled":      true,
	}
	if err := prepareAuthConfig(body); err != nil {
		t.Fatalf("prepareAuthConfig(github) 失败: %v", err)
	}
	if crud.TextField(body, "authUrl") != "https://github.com/login/oauth/authorize" {
		t.Fatalf("GitHub authUrl 默认值错误: %v", body["authUrl"])
	}
	if crud.TextField(body, "mode") != providerModeOAuth2 {
		t.Fatalf("mode = %v", body["mode"])
	}
}

func TestPrepareAuthConfigRequiresEnabledFields(t *testing.T) {
	body := map[string]any{"name": "oidc", "enabled": true}
	if err := prepareAuthConfig(body); err == nil {
		t.Fatal("缺少 issuer/clientId/clientSecret 的 OIDC 配置不应允许直接启用")
	}
	body = map[string]any{"name": "oidc", "enabled": false}
	if err := prepareAuthConfig(body); err != nil {
		t.Fatalf("未启用的 OIDC 配置应允许先保存: %v", err)
	}
}

func TestSanitizedProviderConfigRemovesSecrets(t *testing.T) {
	cfg := map[string]any{
		"name":         "github",
		"clientSecret": "super-secret",
		"bindPassword": "ldap-secret",
		"clientId":     "cid",
	}
	out := sanitizedProviderConfig(cfg)
	if _, ok := out["clientSecret"]; ok {
		t.Fatal("sanitized config 不应包含 clientSecret")
	}
	if _, ok := out["bindPassword"]; ok {
		t.Fatal("sanitized config 不应包含 bindPassword")
	}
	if out["hasClientSecret"] != true || out["hasBindPassword"] != true {
		t.Fatalf("应标记密钥存在: %v", out)
	}
}

func TestPrepareSAMLAuthConfigSLOValidation(t *testing.T) {
	cfg := map[string]any{
		"name":             "ping",
		"enabled":          false,
		"idpMetadataUrl":   "https://idp.example.com/metadata",
		"logoutAllEnabled": true,
		"logoutAllForced":  false,
	}
	if err := prepareAuthConfig(cfg); err != nil {
		t.Fatalf("prepareAuthConfig(SAML) failed: %v", err)
	}
	if cfg["logoutAllSupported"] != true {
		t.Fatalf("SAML Provider 应标记 logoutAllSupported=true: %v", cfg)
	}
	invalid := map[string]any{
		"name":             "ping",
		"enabled":          false,
		"logoutAllEnabled": false,
		"logoutAllForced":  true,
	}
	if err := prepareAuthConfig(invalid); err == nil || !strings.Contains(err.Error(), "强制") {
		t.Fatalf("未启用 SLO 时强制 SLO 应拒绝，got %v", err)
	}
}

func TestBuildSAMLProviderLogoutActionUsesRedirectBinding(t *testing.T) {
	sloURL, _ := url.Parse("https://kcloude.example.com/api/auth/saml/ping/slo")
	metadataURL, _ := url.Parse("https://kcloude.example.com/api/auth/saml/ping/metadata")
	sp := &saml.ServiceProvider{
		EntityID:    "kcloude-sp",
		MetadataURL: *metadataURL,
		SloURL:      *sloURL,
		IDPMetadata: &saml.EntityDescriptor{
			EntityID: "https://idp.example.com",
			IDPSSODescriptors: []saml.IDPSSODescriptor{{
				SSODescriptor: saml.SSODescriptor{
					SingleLogoutServices: []saml.Endpoint{{
						Binding:  saml.HTTPRedirectBinding,
						Location: "https://idp.example.com/slo",
					}},
				},
			}},
		},
	}
	action, err := buildSAMLProviderLogoutAction(sp, "ping", "alice@example.com", "http://127.0.0.1:8080/login")
	if err != nil {
		t.Fatalf("buildSAMLProviderLogoutAction failed: %v", err)
	}
	redirectRaw, _ := action["idpRedirectUrl"].(string)
	redirectURL, err := url.Parse(redirectRaw)
	if err != nil {
		t.Fatalf("invalid redirect URL: %v", err)
	}
	if redirectURL.Scheme != "https" || redirectURL.Host != "idp.example.com" || redirectURL.Path != "/slo" {
		t.Fatalf("unexpected IdP SLO URL: %s", redirectURL.String())
	}
	if redirectURL.Query().Get("SAMLRequest") == "" {
		t.Fatal("SLO 跳转缺少 SAMLRequest")
	}
	relayState := redirectURL.Query().Get("RelayState")
	if relayState == "" {
		t.Fatal("SLO 跳转缺少 RelayState")
	}
	state, ok := consumeProviderState(relayState)
	if !ok {
		t.Fatal("RelayState 未保存到一次性 Provider state")
	}
	if state.Provider != "ping" || state.RedirectURI != "http://127.0.0.1:8080/login" || state.RequestID == "" {
		t.Fatalf("unexpected logout state: %+v", state)
	}
}

func TestSafeProviderLogoutRedirect(t *testing.T) {
	t.Setenv("PUBLIC_URL", "https://kcloude.example.com")
	if got := safeProviderLogoutRedirect("/login"); got != "https://kcloude.example.com/login" {
		t.Fatalf("relative redirect = %q", got)
	}
	if got := safeProviderLogoutRedirect("https://kcloude.example.com/login?ok=1"); got != "https://kcloude.example.com/login?ok=1" {
		t.Fatalf("same-origin redirect = %q", got)
	}
	for _, raw := range []string{"https://evil.example.com/", "//evil.example.com/path", "javascript:alert(1)"} {
		if got := safeProviderLogoutRedirect(raw); got != "https://kcloude.example.com/login" {
			t.Fatalf("unsafe redirect %q was accepted as %q", raw, got)
		}
	}
}
