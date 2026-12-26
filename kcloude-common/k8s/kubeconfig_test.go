package k8s

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestClientsAsUser(t *testing.T) {
	c, err := NewClients([]byte(`apiVersion: v1
kind: Config
current-context: test
clusters:
- name: test
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: test
  context:
    cluster: test
    user: test
users:
- name: test
  user:
    token: test
`), "test")
	if err != nil {
		t.Fatalf("create clients: %v", err)
	}
	impersonated, err := c.AsUser("alice", []string{"system:authenticated", "github:ops"})
	if err != nil {
		t.Fatalf("AsUser failed: %v", err)
	}
	if impersonated.RestConfig.Impersonate.UserName != "alice" {
		t.Fatalf("username = %q", impersonated.RestConfig.Impersonate.UserName)
	}
	if len(impersonated.RestConfig.Impersonate.Groups) != 2 || impersonated.RestConfig.Impersonate.Groups[1] != "github:ops" {
		t.Fatalf("groups = %v", impersonated.RestConfig.Impersonate.Groups)
	}
	if c.RestConfig.Impersonate.UserName != "" {
		t.Fatalf("original client impersonation changed: %+v", c.RestConfig.Impersonate)
	}
}

func TestClientsAsUserEmptyKeepsServerIdentity(t *testing.T) {
	c, err := NewClients([]byte(`apiVersion: v1
kind: Config
current-context: test
clusters:
- name: test
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: test
  context:
    cluster: test
    user: test
users:
- name: test
  user:
    token: test
`), "test")
	if err != nil {
		t.Fatalf("create clients: %v", err)
	}
	got, err := c.AsUser("  ", []string{"ignored"})
	if err != nil {
		t.Fatalf("AsUser failed: %v", err)
	}
	if got != c {
		t.Fatal("empty username should return server identity unchanged")
	}
}

func TestFetchClusterKubeconfigUnwrapsResponseEnvelope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/kubeconfig" || r.URL.Query().Get("name") != "orbstack" {
			t.Errorf("request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		if got := r.Header.Get("X-Internal-Token"); got != "test-internal" {
			t.Errorf("X-Internal-Token = %q", got)
		}
		if got := r.Header.Get("X-Gateway-Auth"); got == "" {
			t.Error("X-Gateway-Auth is empty")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    0,
			"message": "ok",
			"data": map[string]any{
				"name":       "orbstack",
				"context":    "orbstack",
				"kubeconfig": "apiVersion: v1\nkind: Config\n",
			},
		})
	}))
	defer server.Close()
	t.Setenv("SVC_CLUSTER", server.URL)
	t.Setenv("INTERNAL_TOKEN", "test-internal")
	t.Setenv("JWT_SECRET", "test-jwt-secret")

	content, contextName, err := FetchClusterKubeconfig(context.Background(), "orbstack")
	if err != nil {
		t.Fatalf("FetchClusterKubeconfig failed: %v", err)
	}
	if contextName != "orbstack" {
		t.Fatalf("context = %q, want orbstack", contextName)
	}
	if content != "apiVersion: v1\nkind: Config\n" {
		t.Fatalf("kubeconfig content = %q", content)
	}
}

func TestClientsForClusterUsesInternalProxyAndImpersonation(t *testing.T) {
	var gotPath string
	var gotInternal, gotGateway, gotUser string
	var gotGroups []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotInternal = r.Header.Get("X-Internal-Token")
		gotGateway = r.Header.Get("X-Gateway-Auth")
		gotUser = r.Header.Get("Impersonate-User")
		gotGroups = append([]string(nil), r.Header.Values("Impersonate-Group")...)
		if r.URL.Path == "/internal/kubeconfig" {
			t.Error("ClientsForCluster must not fetch plaintext kubeconfig")
			http.Error(w, "unexpected", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"NodeList","items":[]}`)
	}))
	defer server.Close()
	t.Setenv("SVC_CLUSTER", server.URL)
	t.Setenv("INTERNAL_TOKEN", "test-internal")
	t.Setenv("JWT_SECRET", "test-jwt-secret")

	clients, err := ClientsForClusterAs(context.Background(), "orbstack", "alice", []string{"system:authenticated", "github:ops"})
	if err != nil {
		t.Fatalf("ClientsForClusterAs: %v", err)
	}
	if _, err := clients.Kube.CoreV1().Nodes().List(context.Background(), metav1.ListOptions{}); err != nil {
		t.Fatalf("list nodes via proxy: %v", err)
	}
	if gotPath != "/internal/k8s-proxy/orbstack/api/v1/nodes" {
		t.Fatalf("proxy path = %q", gotPath)
	}
	if gotInternal != "test-internal" || gotGateway == "" {
		t.Fatalf("internal headers = %q / %q", gotInternal, gotGateway)
	}
	if gotUser != "alice" {
		t.Fatalf("Impersonate-User = %q", gotUser)
	}
	if strings.Join(gotGroups, ",") != "system:authenticated,github:ops" {
		t.Fatalf("Impersonate-Group = %v", gotGroups)
	}
}
