package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	kubeclient "kcloude/kcloude-common/k8s"
)

func TestFleetClusterSpecFromBodyFiltersAllowedFields(t *testing.T) {
	body := map[string]any{
		"cluster": "remote", "workspace": "team-a", "name": "remote",
		"agentNamespace": "cattle-fleet-system", "hostNetwork": true,
		"agentEnvVars": []any{map[string]any{"name": "HTTP_PROXY", "value": "http://proxy"}},
		"unknownField": "ignored",
	}
	spec := fleetClusterSpecFromBody(body, "cluster-id", "secret-name", "team-a")
	if spec["clientID"] != "cluster-id" || spec["kubeConfigSecret"] != "secret-name" || spec["kubeConfigSecretNamespace"] != "team-a" {
		t.Fatalf("spec = %#v", spec)
	}
	if spec["agentNamespace"] != "cattle-fleet-system" || spec["hostNetwork"] != true {
		t.Fatalf("optional fields missing: %#v", spec)
	}
	for _, key := range []string{"cluster", "workspace", "name", "unknownField"} {
		if _, exists := spec[key]; exists {
			t.Fatalf("spec leaked field %s: %#v", key, spec)
		}
	}
}

func TestBuildAgentKubeconfigValidatesAgentMetadata(t *testing.T) {
	if _, err := buildAgentKubeconfig("", "", "token"); err == nil || !strings.Contains(err.Error(), "API Server") {
		t.Fatalf("missing apiServer error = %v", err)
	}
	if _, err := buildAgentKubeconfig("https://api.example.com:6443", "", "token"); err == nil || !strings.Contains(err.Error(), "CA") {
		t.Fatalf("missing CA error = %v", err)
	}
	ca := base64.StdEncoding.EncodeToString([]byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"))
	content, err := buildAgentKubeconfig("https://api.example.com:6443", ca, "token-123")
	if err != nil {
		t.Fatalf("buildAgentKubeconfig: %v", err)
	}
	if !strings.Contains(content, "https://api.example.com:6443") || !strings.Contains(content, "token-123") {
		t.Fatalf("kubeconfig content = %s", content)
	}
}

func TestFleetTargetSecretNameIsDeterministic(t *testing.T) {
	a := fleetTargetSecretName("cluster-id", "remote")
	b := fleetTargetSecretName("cluster-id", "remote")
	c := fleetTargetSecretName("", "remote")
	if a != b || a == c || !strings.HasPrefix(a, "kcloude-fleet-target-") {
		t.Fatalf("secret names = %q / %q / %q", a, b, c)
	}
}

func TestFindFleetClusterRegistrationsAcrossWorkspaces(t *testing.T) {
	clusterA := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": fleetGroup + "/" + fleetAPIVersion, "kind": "Cluster",
		"metadata": map[string]any{
			"name": "remote", "namespace": "team-a",
			"labels": map[string]any{fleetClusterIDLabel: "cluster-id", fleetClusterNameLabel: "remote"},
		},
		"spec": map[string]any{"clientID": "cluster-id"},
	}}
	clusterB := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": fleetGroup + "/" + fleetAPIVersion, "kind": "Cluster",
		"metadata": map[string]any{
			"name": "remote-copy", "namespace": "team-b",
			"labels": map[string]any{fleetClusterNameLabel: "remote"},
		},
		"spec": map[string]any{"clientID": "other-id"},
	}}
	dynamicClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		gvrFleetClusters: "ClusterList",
	}, clusterA, clusterB)
	kubeClient := k8sfake.NewSimpleClientset(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", Labels: map[string]string{fleetWorkspaceLabel: "true"}}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-b", Labels: map[string]string{fleetWorkspaceLabel: "true"}}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: fleetLocalNamespace}},
	)
	clients := &kubeclient.Clients{Kube: kubeClient, Dynamic: dynamicClient}
	refs, err := findFleetClusterRegistrations(context.Background(), clients, "cluster-id", "remote")
	if err != nil {
		t.Fatalf("findFleetClusterRegistrations: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("refs = %#v", refs)
	}
	workspaces := map[string]bool{}
	for _, ref := range refs {
		workspaces[ref.workspace] = true
	}
	if !workspaces["team-a"] || !workspaces["team-b"] {
		t.Fatalf("workspaces = %#v", workspaces)
	}
}

func TestFleetErrorStatusMappings(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{errors.New("Fleet 尚未安装"), http.StatusPreconditionFailed},
		{errors.New("Agent 未上报 API Server"), http.StatusPreconditionFailed},
		{errors.New("集群已注册到 Fleet Workspace"), http.StatusConflict},
		{errors.New("只有 cluster-owner 可以注册集群"), http.StatusForbidden},
		{errors.New("缺少 cluster 参数"), http.StatusBadRequest},
	}
	for _, item := range cases {
		if got := fleetErrorStatus(item.err); got != item.want {
			t.Errorf("fleetErrorStatus(%q) = %d, want %d", item.err, got, item.want)
		}
	}
}

func TestValidateGitRepoRequestExtendedFields(t *testing.T) {
	valid := map[string]any{
		"workspace": "team-a", "repo": "https://git.example.com/team/apps.git",
		"targets":       []any{map[string]any{"clusterName": "local"}},
		"keepResources": true, "deleteNamespace": false, "disablePolling": true,
		"serviceAccount": "fleet", "targetNamespace": "apps",
		"clientSecretName": "client-secret", "helmSecretName": "helm-secret",
		"helmSecretNameForPaths": "helm-paths", "helmRepoURLRegex": "^https://charts\\.example\\.com/",
		"caBundle":              "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
		"insecureSkipTLSVerify": true, "imageScanInterval": "1h",
		"correctDrift":    map[string]any{"enabled": true, "force": true, "keepFailHistory": true},
		"imageScanCommit": map[string]any{"authorName": "Fleet", "authorEmail": "fleet@example.com", "messageTemplate": "update"},
		"ociRegistry":     map[string]any{"reference": "oci://registry.example.com/charts", "authSecretName": "oci-auth", "basicHTTP": false, "insecureSkipTLS": true},
	}
	if err := validateGitRepoRequest(valid); err != nil {
		t.Fatalf("valid extended request rejected: %v", err)
	}
	invalid := []map[string]any{
		{"workspace": "team-a", "repo": "https://git.example.com/apps.git", "targets": []any{map[string]any{"clusterName": "local"}}, "unknown": true},
		{"workspace": "team-a", "repo": "https://git.example.com/apps.git", "targets": []any{map[string]any{"clusterName": "local"}}, "imageScanInterval": "soon"},
		{"workspace": "team-a", "repo": "https://git.example.com/apps.git", "targets": []any{map[string]any{"clusterName": "local"}}, "correctDrift": map[string]any{"enabled": true, "unknown": true}},
		{"workspace": "team-a", "repo": "https://git.example.com/apps.git", "targets": []any{map[string]any{"clusterName": "local"}}, "ociRegistry": map[string]any{"reference": ""}},
		{"workspace": "team-a", "repo": "https://git.example.com/apps.git", "targets": []any{map[string]any{"clusterName": "local"}}, "caBundle": "not-a-pem"},
	}
	for _, body := range invalid {
		if err := validateGitRepoRequest(body); err == nil {
			t.Errorf("validateGitRepoRequest(%#v) should fail", body)
		}
	}
}

func TestFleetTokenConfigDefaultsAndOverrides(t *testing.T) {
	t.Setenv("FLEET_TARGET_TOKEN_TTL", "30m")
	t.Setenv("FLEET_TARGET_TOKEN_RENEW_BEFORE", "10m")
	t.Setenv("FLEET_TARGET_TOKEN_RENEW_INTERVAL", "15s")
	if got := fleetTokenTTL(); got != 30*time.Minute {
		t.Fatalf("ttl = %s", got)
	}
	if got := fleetTokenRenewBefore(); got != 10*time.Minute {
		t.Fatalf("renewBefore = %s", got)
	}
	if got := fleetTokenRenewInterval(); got != 15*time.Second {
		t.Fatalf("renewInterval = %s", got)
	}
	t.Setenv("FLEET_TARGET_TOKEN_TTL", "1m")
	if got := fleetTokenTTL(); got != time.Hour {
		t.Fatalf("invalid ttl fallback = %s", got)
	}
}
