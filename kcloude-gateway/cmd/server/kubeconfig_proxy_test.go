package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/config"
)

func startGatewayTestServer(t *testing.T, gw *Gateway) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	h := server.Default(server.WithHostPorts(addr))
	h.Any("/k8s/clusters/:clusterId/*path", gw.proxyKubeconfig)
	go func() { _ = h.Engine.Run() }()
	t.Cleanup(func() { _ = h.Engine.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("gateway test server did not start: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "http://" + addr
}

func gatewayTestRequest(t *testing.T, method, targetURL string, headers map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, targetURL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("request gateway: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestKubeconfigProxyResolvesRBACAndStripsSpoofedImpersonation(t *testing.T) {
	t.Setenv("INTERNAL_TOKEN", "gw-internal")
	t.Setenv("JWT_SECRET", "gw-jwt-secret")
	var clusterPath, clusterAuth, clusterUser, clusterInternal string
	var clusterGroups []string
	clusterService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clusterPath = r.URL.Path
		clusterAuth = r.Header.Get("Authorization")
		clusterUser = r.Header.Get("Impersonate-User")
		clusterGroups = append([]string(nil), r.Header.Values("Impersonate-Group")...)
		clusterInternal = r.Header.Get("X-Internal-Token")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[]}`))
	}))
	defer clusterService.Close()
	systemService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/verify-kubeconfig-token" {
			t.Errorf("system path = %q", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["token"] != "kc_test_token" || body["clusterId"] != "c-0123456789abcdef" {
			t.Errorf("verify body = %#v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "message": "ok",
			"data": map[string]any{"username": "alice", "clusterId": "c-0123456789abcdef", "clusterName": "orbstack", "status": "Active"},
		})
	}))
	defer systemService.Close()
	authService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/rbac/authorize" {
			t.Errorf("auth path = %q", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["actor"] != "alice" || body["cluster"] != "orbstack" {
			t.Errorf("authorize body = %#v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "message": "ok",
			"data": map[string]any{
				"allowed": true, "admin": false, "allClusters": false,
				"clusters": []string{"orbstack"}, "allNamespaces": false,
				"namespaces": []string{"team-a"}, "groups": []string{"system:authenticated", "github:ops"},
			},
		})
	}))
	defer authService.Close()

	gw := &Gateway{
		HTTP: &http.Client{},
		Services: map[string]string{
			"cluster": clusterService.URL, "system": systemService.URL, "security": authService.URL, "auth": authService.URL,
		},
	}
	baseURL := startGatewayTestServer(t, gw)
	status, body := gatewayTestRequest(t, http.MethodGet,
		baseURL+"/k8s/clusters/c-0123456789abcdef/api/v1/pods?watch=true",
		map[string]string{
			"Authorization":     "Bearer kc_test_token",
			"Impersonate-User":  "spoofed-admin",
			"Impersonate-Group": "system:masters",
		})
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if clusterPath != "/internal/k8s-proxy/c-0123456789abcdef/api/v1/pods" {
		t.Fatalf("cluster path = %q", clusterPath)
	}
	if clusterAuth != "" {
		t.Fatalf("kubeconfig bearer token leaked to cluster service: %q", clusterAuth)
	}
	if clusterInternal != "gw-internal" {
		t.Fatalf("internal token = %q", clusterInternal)
	}
	if clusterUser != "alice" {
		t.Fatalf("Impersonate-User = %q, want alice", clusterUser)
	}
	if strings.Join(clusterGroups, ",") != "system:authenticated,github:ops" {
		t.Fatalf("Impersonate-Group = %v", clusterGroups)
	}
	if strings.Contains(body, "kc_test_token") {
		t.Fatal("response leaked kubeconfig token")
	}
	_ = config.InternalToken()
}

func TestKubeconfigProxyDeniesUserWithoutClusterRBAC(t *testing.T) {
	t.Setenv("INTERNAL_TOKEN", "gw-internal")
	t.Setenv("JWT_SECRET", "gw-jwt-secret")
	clusterCalled := false
	clusterService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clusterCalled = true
		w.WriteHeader(http.StatusOK)
	}))
	defer clusterService.Close()
	systemService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "data": map[string]any{"username": "bob", "clusterId": "c-0123456789abcdef", "clusterName": "orbstack", "status": "Active"},
		})
	}))
	defer systemService.Close()
	authService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"allowed": false, "reason": "no cluster binding"}})
	}))
	defer authService.Close()
	gw := &Gateway{HTTP: &http.Client{}, Services: map[string]string{"cluster": clusterService.URL, "system": systemService.URL, "security": authService.URL}}
	baseURL := startGatewayTestServer(t, gw)
	status, body := gatewayTestRequest(t, http.MethodGet,
		baseURL+"/k8s/clusters/c-0123456789abcdef/api/v1/pods",
		map[string]string{"Authorization": "Bearer kc_test_token"})
	if status != http.StatusForbidden {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if clusterCalled {
		t.Fatal("denied kubeconfig request must not reach the cluster proxy")
	}
}
