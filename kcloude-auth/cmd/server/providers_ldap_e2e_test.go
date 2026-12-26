package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"

	ldapmsg "github.com/vjeantet/goldap/message"
	ldapserver "github.com/vjeantet/ldapserver"
)

const (
	testLDAPAdminDN   = "cn=admin,dc=example,dc=com"
	testLDAPAdminPass = "admin-pass"
	testLDAPUserDN    = "uid=alice,ou=users,dc=example,dc=com"
	testLDAPUserPass  = "alice-pass"
	testLDAPUserBase  = "ou=users,dc=example,dc=com"
	testLDAPGroupBase = "ou=groups,dc=example,dc=com"
)

type mockLDAPIdP struct {
	address string
	mu      sync.Mutex
	groups  []string
}

func newMockLDAPIdP(t *testing.T) *mockLDAPIdP {
	t.Helper()
	ldapserver.Logger = log.New(io.Discard, "", 0)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock LDAP: %v", err)
	}
	mock := &mockLDAPIdP{
		address: listener.Addr().String(),
		groups:  []string{"ops", "dev"},
	}
	server := ldapserver.NewServer()
	routes := ldapserver.NewRouteMux()
	routes.Bind(mock.handleBind)
	routes.Search(mock.handleSearch)
	server.Handle(routes)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	return mock
}

func (m *mockLDAPIdP) setGroups(groups []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.groups = append([]string(nil), groups...)
}

func (m *mockLDAPIdP) handleBind(w ldapserver.ResponseWriter, msg *ldapserver.Message) {
	request := msg.GetBindRequest()
	if request.AuthenticationChoice() != "simple" {
		response := ldapserver.NewBindResponse(ldapserver.LDAPResultAuthMethodNotSupported)
		w.Write(response)
		return
	}
	dn := string(request.Name())
	password := string(request.AuthenticationSimple())
	if (dn == testLDAPAdminDN && password == testLDAPAdminPass) ||
		(dn == testLDAPUserDN && password == testLDAPUserPass) {
		w.Write(ldapserver.NewBindResponse(ldapserver.LDAPResultSuccess))
		return
	}
	response := ldapserver.NewBindResponse(ldapserver.LDAPResultInvalidCredentials)
	response.SetDiagnosticMessage("invalid credentials")
	w.Write(response)
}

func (m *mockLDAPIdP) handleSearch(w ldapserver.ResponseWriter, msg *ldapserver.Message) {
	request := msg.GetSearchRequest()
	base := strings.ToLower(string(request.BaseObject()))
	if strings.Contains(base, "groups") {
		m.mu.Lock()
		groups := append([]string(nil), m.groups...)
		m.mu.Unlock()
		for _, group := range groups {
			entry := ldapserver.NewSearchResultEntry(fmt.Sprintf("cn=%s,%s", group, testLDAPGroupBase))
			entry.AddAttribute("cn", ldapmsg.AttributeValue(group))
			w.Write(entry)
		}
	} else {
		entry := ldapserver.NewSearchResultEntry(testLDAPUserDN)
		entry.AddAttribute("uid", "alice")
		entry.AddAttribute("sAMAccountName", "alice")
		entry.AddAttribute("cn", "Alice")
		entry.AddAttribute("displayName", "Alice LDAP")
		entry.AddAttribute("mail", "alice@example.com")
		w.Write(entry)
	}
	w.Write(ldapserver.NewSearchResultDoneResponse(ldapserver.LDAPResultSuccess))
}

func (m *mockLDAPIdP) config(provider string) map[string]any {
	return map[string]any{
		"name":            provider,
		"enabled":         true,
		"ldapUrl":         "ldap://" + m.address,
		"bindDN":          testLDAPAdminDN,
		"bindPassword":    testLDAPAdminPass,
		"userSearchBase":  testLDAPUserBase,
		"groupSearchBase": testLDAPGroupBase,
	}
}

func TestRancherProvidersEndToEndLDAP(t *testing.T) {
	e := setupProviderE2E(t)
	idp := newMockLDAPIdP(t)
	for _, provider := range []string{"activedirectory", "openldap", "freeipa"} {
		t.Run(provider, func(t *testing.T) {
			idp.setGroups([]string{"ops", "dev"})
			e.seedProviderConfig(t, idp.config(provider))
			login := e.requestJSON(t, http.MethodPost, "/api/auth/ldap/login", map[string]any{
				"provider": provider,
				"username": "alice",
				"password": testLDAPUserPass,
			}, nil)
			if login.Code != http.StatusOK {
				t.Fatalf("%s LDAP login status=%d body=%s", provider, login.Code, login.Body.String())
			}
			code, message, data := decodeEnvelope(t, login)
			if code != 0 {
				t.Fatalf("%s LDAP login failed: %s", provider, message)
			}
			token := fmt.Sprint(data["token"])
			username := provider + ":alice"
			e.verifyToken(t, token, username)
			assertGroups(t, e.groupsFor(provider, username), []string{"dev", "ops"})

			badLogin := e.requestJSON(t, http.MethodPost, "/api/auth/ldap/login", map[string]any{
				"provider": provider,
				"username": "alice",
				"password": "wrong-password",
			}, nil)
			if badLogin.Code != http.StatusUnauthorized {
				t.Fatalf("%s wrong LDAP password should be 401, got %d body=%s", provider, badLogin.Code, badLogin.Body.String())
			}

			idp.setGroups([]string{"platform", "dev"})
			refresh := e.requestJSON(t, http.MethodPost, "/api/auth/providers/"+provider+"/refresh", map[string]any{"username": username}, nil)
			code, message, _ = decodeEnvelope(t, refresh)
			if refresh.Code != http.StatusOK || code != 0 {
				t.Fatalf("%s LDAP refresh failed: HTTP %d code=%d message=%s", provider, refresh.Code, code, message)
			}
			assertGroups(t, e.groupsFor(provider, username), []string{"dev", "platform"})
		})
	}
}
