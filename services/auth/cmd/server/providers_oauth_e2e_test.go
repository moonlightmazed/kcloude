package main

import (
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	kubeutil "kcloude/kcloude-common/k8s"
)

type mockOAuthOIDC struct {
	server *httptest.Server
	key    *rsa.PrivateKey
	kid    string

	mu      sync.Mutex
	groups  map[string][]string
	nonces  map[string]string
	tokens  map[string]string
	counter int
}

func newMockOAuthOIDC(t *testing.T) *mockOAuthOIDC {
	t.Helper()
	key, _, _ := newTestRSAIdentity(t, "kcloude-provider-e2e-idp")
	m := &mockOAuthOIDC{
		key:    key,
		kid:    "kcloude-e2e-key",
		groups: map[string][]string{},
		nonces: map[string]string{},
		tokens: map[string]string{},
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.serveHTTP))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockOAuthOIDC) setGroups(clientID string, groups []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.groups[clientID] = append([]string(nil), groups...)
}

func (m *mockOAuthOIDC) setNonce(clientID, nonce string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nonces[clientID] = nonce
}

func (m *mockOAuthOIDC) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/oauth/authorize":
		w.WriteHeader(http.StatusOK)
	case "/oauth/token":
		m.serveToken(w, r)
	case "/oauth/userinfo":
		m.serveUserInfo(w, r)
	case "/issuer/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 m.server.URL + "/issuer",
			"authorization_endpoint": m.server.URL + "/oauth/authorize",
			"token_endpoint":         m.server.URL + "/oauth/token",
			"userinfo_endpoint":      m.server.URL + "/oauth/userinfo",
			"jwks_uri":               m.server.URL + "/jwks",
			"end_session_endpoint":   m.server.URL + "/oauth/logout",
		})
	case "/jwks":
		pub := m.key.PublicKey
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA",
				"kid": m.kid,
				"use": "sig",
				"alg": "RS256",
				"n":   b64URLRaw(pub.N.Bytes()),
				"e":   b64URLRaw(big.NewInt(int64(pub.E)).Bytes()),
			}},
		})
	default:
		http.NotFound(w, r)
	}
}

func (m *mockOAuthOIDC) serveToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	clientID := strings.TrimSpace(r.Form.Get("client_id"))
	if clientID == "" || r.Form.Get("code") == "" {
		http.Error(w, "missing client_id or code", http.StatusBadRequest)
		return
	}
	if clientSecret := r.Form.Get("client_secret"); clientSecret != "oauth-secret" {
		http.Error(w, "invalid client_secret", http.StatusUnauthorized)
		return
	}
	m.mu.Lock()
	m.counter++
	accessToken := fmt.Sprintf("access|%s|%d", clientID, m.counter)
	m.tokens[accessToken] = clientID
	nonce := m.nonces[clientID]
	m.mu.Unlock()
	claims := jwt.MapClaims{
		"iss":   m.server.URL + "/issuer",
		"aud":   clientID,
		"sub":   clientID + ":alice",
		"iat":   time.Now().Unix(),
		"exp":   time.Now().Add(time.Hour).Unix(),
		"nonce": nonce,
	}
	idToken := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	idToken.Header["kid"] = m.kid
	signed, err := idToken.SignedString(m.key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": accessToken,
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     signed,
	})
}

func (m *mockOAuthOIDC) serveUserInfo(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	m.mu.Lock()
	clientID := m.tokens[token]
	groups := append([]string(nil), m.groups[clientID]...)
	m.mu.Unlock()
	if clientID == "" {
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"preferred_username": "alice",
		"name":               "Alice " + clientID,
		"email":              "alice@example.com",
		"groups":             groups,
	})
}

func (m *mockOAuthOIDC) oauthConfig(provider, clientID string) map[string]any {
	return map[string]any{
		"name":         provider,
		"enabled":      true,
		"authUrl":      m.server.URL + "/oauth/authorize",
		"tokenUrl":     m.server.URL + "/oauth/token",
		"userInfoUrl":  m.server.URL + "/oauth/userinfo",
		"clientId":     clientID,
		"clientSecret": "oauth-secret",
		"scopes":       "email profile groups",
	}
}

func (m *mockOAuthOIDC) oidcConfig(provider, clientID string) map[string]any {
	return map[string]any{
		"name":         provider,
		"enabled":      true,
		"issuerUrl":    m.server.URL + "/issuer",
		"clientId":     clientID,
		"clientSecret": "oauth-secret",
		"scopes":       "openid profile email groups",
	}
}

func TestRancherProvidersEndToEndOAuth2(t *testing.T) {
	e := setupProviderE2E(t)
	idp := newMockOAuthOIDC(t)
	for _, provider := range []string{"github", "googleoauth", "azuread"} {
		t.Run(provider, func(t *testing.T) {
			clientID := provider + "-client"
			idp.setGroups(clientID, []string{"ops"})
			e.seedProviderConfig(t, idp.oauthConfig(provider, clientID))
			runOAuthProviderE2E(t, e, idp, provider, clientID, false)
		})
	}
}

func TestRancherProvidersEndToEndOIDC(t *testing.T) {
	e := setupProviderE2E(t)
	idp := newMockOAuthOIDC(t)
	for _, provider := range []string{"oidc", "keycloakoidc", "genericoidc"} {
		t.Run(provider, func(t *testing.T) {
			clientID := provider + "-client"
			idp.setGroups(clientID, []string{"ops"})
			e.seedProviderConfig(t, idp.oidcConfig(provider, clientID))
			runOAuthProviderE2E(t, e, idp, provider, clientID, true)
		})
	}
}

func runOAuthProviderE2E(t *testing.T, e *providerE2E, idp *mockOAuthOIDC, provider, clientID string, oidc bool) {
	t.Helper()
	start := e.request(http.MethodGet, "/api/auth/oauth/"+provider+"/start", nil, "", nil)
	if start.Code != http.StatusFound {
		t.Fatalf("%s start status = %d body=%s", provider, start.Code, start.Body.String())
	}
	authRedirect, err := url.Parse(start.Header().Get("Location"))
	if err != nil {
		t.Fatalf("%s parse authorize URL: %v", provider, err)
	}
	query := authRedirect.Query()
	if authRedirect.Path != "/oauth/authorize" {
		t.Fatalf("%s authorize path = %s", provider, authRedirect.Path)
	}
	if query.Get("client_id") != clientID || query.Get("response_type") != "code" || query.Get("state") == "" {
		t.Fatalf("%s authorize query invalid: %s", provider, authRedirect.RawQuery)
	}
	if oidc {
		if nonce := query.Get("nonce"); nonce == "" {
			t.Fatalf("%s OIDC authorize request missing nonce", provider)
		} else {
			idp.setNonce(clientID, nonce)
		}
	}
	callbackQuery := url.Values{
		"code":  {"provider-e2e-code"},
		"state": {query.Get("state")},
	}
	callback := e.request(http.MethodGet, "/api/auth/oauth/"+provider+"/callback?"+callbackQuery.Encode(), nil, "", nil)
	token := redirectToken(t, callback)
	username := provider + ":alice"
	e.verifyToken(t, token, username)
	assertGroups(t, e.groupsFor(provider, username), []string{"ops"})

	user := e.userData(t, username)
	encryptedToken := fmt.Sprint(user["providerAccessTokenEnc"])
	if encryptedToken == "" || encryptedToken == "<nil>" || encryptedToken == "access|"+clientID+"|1" {
		t.Fatalf("%s provider access token was not encrypted: %q", provider, encryptedToken)
	}
	plainToken, err := kubeutil.DecryptSecret(encryptedToken)
	if err != nil || !strings.HasPrefix(plainToken, "access|"+clientID+"|") {
		t.Fatalf("%s decrypt provider access token: %q err=%v", provider, plainToken, err)
	}

	idp.setGroups(clientID, []string{"dev", "platform"})
	refresh := e.requestJSON(t, http.MethodPost, "/api/auth/providers/"+provider+"/refresh", map[string]any{"username": username}, nil)
	code, message, data := decodeEnvelope(t, refresh)
	if code != 0 {
		t.Fatalf("%s group refresh failed: %s", provider, message)
	}
	rawGroups, _ := data["groups"].([]any)
	gotResponse := make([]string, 0, len(rawGroups))
	for _, item := range rawGroups {
		gotResponse = append(gotResponse, fmt.Sprint(item))
	}
	assertGroups(t, gotResponse, []string{"dev", "platform"})
	assertGroups(t, e.groupsFor(provider, username), []string{"dev", "platform"})
}
