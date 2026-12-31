package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

func TestBackoffDelaysFollowAgentReconnectSchedule(t *testing.T) {
	want := []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second, 30 * time.Second}
	for i, expected := range want {
		if got := reconnectDelay(i); got != expected {
			t.Errorf("reconnectDelay(%d) = %v, want %v", i, got, expected)
		}
	}
}

func TestExchangeRegistrationTokenReturnsLongLivedCredential(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    0,
			"message": "ok",
			"data": map[string]any{
				"clusterId":  "c-0123456789abcdef",
				"credential": "ka_abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdef",
				"cluster":    map[string]any{"name": "orbstack"},
			},
		})
	}))
	defer server.Close()
	credential, err := exchangeRegistrationToken(context.Background(), server.Client(), server.URL, "c-0123456789abcdef", "crt_token", AgentInfo{
		AgentVersion: "test-1", KubernetesVersion: "v1.36.5+orb1", Capabilities: []string{"nodes"},
	})
	if err != nil {
		t.Fatalf("exchangeRegistrationToken: %v", err)
	}
	if credential != "ka_abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdef" {
		t.Fatalf("credential = %q", credential)
	}
	if gotPath != "/v1/agent/register" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotBody["clusterId"] != "c-0123456789abcdef" || gotBody["token"] != "crt_token" || gotBody["agentVersion"] != "test-1" {
		t.Fatalf("register body = %#v", gotBody)
	}
}

func TestExchangeRegistrationTokenConvertsWebSocketURLToHTTP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/agent/register" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "data": map[string]any{"credential": "ka_abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"},
		})
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	if _, err := exchangeRegistrationToken(context.Background(), server.Client(), wsURL, "c-0123456789abcdef", "crt_token", AgentInfo{}); err != nil {
		t.Fatalf("exchange with websocket-style server URL: %v", err)
	}
}

func TestKubeProxyUsesAgentIdentityAndKeepsImpersonation(t *testing.T) {
	var gotAuth, gotImpersonateUser string
	var gotImpersonateGroups []string
	var gotInternal string
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotImpersonateUser = r.Header.Get("Impersonate-User")
		gotImpersonateGroups = append([]string(nil), r.Header.Values("Impersonate-Group")...)
		gotInternal = r.Header.Get("X-Internal-Token")
		if r.URL.Path != "/api/v1/nodes" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"NodeList","items":[]}`)
	}))
	defer apiServer.Close()

	handler, err := newKubeProxyHandler(apiServer.URL, "service-account-token", nil)
	if err != nil {
		t.Fatalf("newKubeProxyHandler: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://agent.internal/api/v1/nodes?watch=true", nil)
	req.Header.Set("Authorization", "Bearer spoofed-client-token")
	req.Header.Set("X-Internal-Token", "should-not-forward")
	req.Header.Set("Impersonate-User", "alice")
	req.Header.Add("Impersonate-Group", "system:authenticated")
	req.Header.Add("Impersonate-Group", "github:ops")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if gotAuth != "Bearer service-account-token" {
		t.Fatalf("upstream Authorization = %q, agent SA identity must replace client token", gotAuth)
	}
	if gotImpersonateUser != "alice" {
		t.Fatalf("Impersonate-User = %q", gotImpersonateUser)
	}
	if strings.Join(gotImpersonateGroups, ",") != "system:authenticated,github:ops" {
		t.Fatalf("Impersonate-Group = %v", gotImpersonateGroups)
	}
	if gotInternal != "" {
		t.Fatalf("platform internal header leaked to Kubernetes API: %q", gotInternal)
	}
}

func TestParseKubectlCommandAllowsOnlyKubectlArgs(t *testing.T) {
	for _, command := range []string{
		"kubectl get pods -n default",
		"get pods -A",
		"kubectl exec pod-a -n team-a -- sh -c 'echo hello'",
		`kubectl get pods -l "app=web"`,
	} {
		args, err := parseKubectlCommand(command)
		if err != nil {
			t.Errorf("command %q should be accepted: %v", command, err)
			continue
		}
		if len(args) == 0 || args[0] == "kubectl" {
			t.Errorf("command %q parsed args = %v, expected normalized kubectl args", command, args)
		}
	}
	for _, command := range []string{
		"",
		"sh -c id",
		"bash",
		"/bin/sh -c id",
		"rm -rf /",
		"kubectl get pods; rm -rf /",
		"kubectl get pods && id",
		"kubectl get pods | cat",
		"kubectl get pods > /tmp/x",
		"kubectl get pods $(id)",
		"kubectl get pods `id`",
		"kubectl get pods --as=root",
		"kubectl get pods --kubeconfig=/tmp/evil",
	} {
		if args, err := parseKubectlCommand(command); err == nil {
			t.Errorf("command %q must be rejected, parsed as %v", command, args)
		}
	}
}

func TestReportedAPIServerURLPrefersOverride(t *testing.T) {
	cfg := &rest.Config{Host: "https://10.43.0.1:443/"}
	t.Setenv("KCLOUDE_APISERVER_URL", "https://192.168.117.2:6443/")
	if got := reportedAPIServerURL(cfg); got != "https://192.168.117.2:6443" {
		t.Fatalf("reportedAPIServerURL = %q", got)
	}
	t.Setenv("KCLOUDE_APISERVER_URL", "")
	if got := reportedAPIServerURL(cfg); got != "https://10.43.0.1:443" {
		t.Fatalf("reportedAPIServerURL fallback = %q", got)
	}
}
