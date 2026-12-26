package main

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/logger"
	"github.com/crewjam/saml/samlsp"
	dsig "github.com/russellhaering/goxmldsig"
)

type mockSAMLIdP struct {
	server *httptest.Server
	idp    *saml.IdentityProvider

	mu         sync.Mutex
	spMetadata *saml.EntityDescriptor
	groups     []string
}

func newMockSAMLIdP(t *testing.T) *mockSAMLIdP {
	t.Helper()
	key, cert, _ := newTestRSAIdentity(t, "kcloude-saml-e2e-idp")
	m := &mockSAMLIdP{groups: []string{"ops", "dev"}}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/metadata":
			raw, err := xml.MarshalIndent(m.idp.Metadata(), "", "  ")
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/samlmetadata+xml")
			_, _ = w.Write(raw)
		case "/sso":
			m.idp.ServeSSO(w, r)
		case "/slo":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.server.Close)
	metadataURL, _ := url.Parse(m.server.URL + "/metadata")
	ssoURL, _ := url.Parse(m.server.URL + "/sso")
	sloURL, _ := url.Parse(m.server.URL + "/slo")
	m.idp = &saml.IdentityProvider{
		Key:                     key,
		Signer:                  key,
		Certificate:             cert,
		Logger:                  logger.DefaultLogger,
		MetadataURL:             *metadataURL,
		SSOURL:                  *ssoURL,
		LogoutURL:               *sloURL,
		SignatureMethod:         dsig.RSASHA256SignatureMethod,
		ServiceProviderProvider: &mockSAMLServiceProvider{m: m},
		SessionProvider:         &mockSAMLSessionProvider{m: m},
	}
	return m
}

func (m *mockSAMLIdP) setSPMetadata(metadata *saml.EntityDescriptor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.spMetadata = metadata
}

func (m *mockSAMLIdP) setGroups(groups []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.groups = append([]string(nil), groups...)
}

func (m *mockSAMLIdP) config(provider string) map[string]any {
	return map[string]any{
		"name":             provider,
		"enabled":          true,
		"idpMetadataUrl":   m.server.URL + "/metadata",
		"logoutAllEnabled": true,
	}
}

type mockSAMLServiceProvider struct{ m *mockSAMLIdP }

func (p *mockSAMLServiceProvider) GetServiceProvider(_ *http.Request, _ string) (*saml.EntityDescriptor, error) {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	if p.m.spMetadata == nil {
		return nil, fmt.Errorf("SP metadata not loaded")
	}
	return p.m.spMetadata, nil
}

type mockSAMLSessionProvider struct{ m *mockSAMLIdP }

func (p *mockSAMLSessionProvider) GetSession(_ http.ResponseWriter, _ *http.Request, _ *saml.IdpAuthnRequest) *saml.Session {
	p.m.mu.Lock()
	groups := append([]string(nil), p.m.groups...)
	p.m.mu.Unlock()
	now := time.Now()
	return &saml.Session{
		ID:             "kcloude-e2e-session",
		CreateTime:     now,
		ExpireTime:     now.Add(time.Hour),
		NameID:         "alice",
		UserName:       "alice",
		UserEmail:      "alice@example.com",
		UserCommonName: "Alice SAML",
		Groups:         groups,
	}
}

func TestRancherProvidersEndToEndSAML(t *testing.T) {
	e := setupProviderE2E(t)
	idp := newMockSAMLIdP(t)
	for _, provider := range []string{"ping", "adfs", "keycloak", "okta", "shibboleth"} {
		t.Run(provider, func(t *testing.T) {
			idp.setGroups([]string{"ops", "dev"})
			e.seedProviderConfig(t, idp.config(provider))

			metadataResponse := e.request(http.MethodGet, "/api/auth/saml/"+provider+"/metadata", nil, "", nil)
			if metadataResponse.Code != http.StatusOK {
				t.Fatalf("%s SP metadata status=%d body=%s", provider, metadataResponse.Code, metadataResponse.Body.String())
			}
			spMetadata, err := samlsp.ParseMetadata(metadataResponse.Body.Bytes())
			if err != nil {
				t.Fatalf("%s parse SP metadata: %v", provider, err)
			}
			idp.setSPMetadata(spMetadata)

			start := e.request(http.MethodGet, "/api/auth/saml/"+provider+"/start", nil, "", nil)
			if start.Code != http.StatusFound {
				t.Fatalf("%s SAML start status=%d body=%s", provider, start.Code, start.Body.String())
			}
			authRedirect, err := url.Parse(start.Header().Get("Location"))
			if err != nil {
				t.Fatalf("%s parse SAML redirect: %v", provider, err)
			}
			if authRedirect.Path != "/sso" || authRedirect.Query().Get("SAMLRequest") == "" || authRedirect.Query().Get("RelayState") == "" {
				t.Fatalf("%s invalid IdP redirect: %s", provider, authRedirect.String())
			}

			authnResponse, err := http.Get(authRedirect.String())
			if err != nil {
				t.Fatalf("%s call mock IdP SSO: %v", provider, err)
			}
			formHTML, _ := io.ReadAll(authnResponse.Body)
			_ = authnResponse.Body.Close()
			if authnResponse.StatusCode != http.StatusOK {
				t.Fatalf("%s mock IdP SSO status=%d body=%s", provider, authnResponse.StatusCode, formHTML)
			}
			samlResponse := extractHTMLInput(string(formHTML), "SAMLResponse")
			relayState := extractHTMLInput(string(formHTML), "RelayState")
			if samlResponse == "" || relayState == "" {
				t.Fatalf("%s mock IdP response form missing SAMLResponse/RelayState: %s", provider, formHTML)
			}
			form := url.Values{
				"SAMLResponse": {samlResponse},
				"RelayState":   {relayState},
			}
			body, contentType := formBody(form)
			acs := e.request(http.MethodPost, "/api/auth/saml/"+provider+"/acs", body, contentType, nil)
			token := redirectToken(t, acs)
			username := provider + ":alice"
			e.verifyToken(t, token, username)
			assertGroups(t, e.groupsFor(provider, username), []string{"dev", "ops"})

			logout := e.requestJSON(t, http.MethodPost, "/api/auth/providers/"+provider+"/logout", map[string]any{
				"finalRedirectUrl": "/login",
			}, map[string]string{"X-Auth-User": username})
			code, message, data := decodeEnvelope(t, logout)
			if logout.Code != http.StatusOK || code != 0 {
				t.Fatalf("%s SLO logout failed: HTTP %d code=%d message=%s", provider, logout.Code, code, message)
			}
			idpRedirect := fmt.Sprint(data["idpRedirectUrl"])
			parsedLogout, err := url.Parse(idpRedirect)
			if err != nil || parsedLogout.Path != "/slo" || parsedLogout.Query().Get("SAMLRequest") == "" {
				t.Fatalf("%s SLO redirect invalid: %q err=%v", provider, idpRedirect, err)
			}
		})
	}
}
