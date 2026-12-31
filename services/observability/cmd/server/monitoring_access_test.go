package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	kubeclient "kcloude/kcloude-common/k8s"
)

func inClusterClient(status int, body string) (*kubeclient.Clients, *int) {
	calls := 0
	restConfig := &rest.Config{
		Host: "http://cluster.test",
		WrapTransport: func(_ http.RoundTripper) http.RoundTripper {
			return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				return testHTTPResponse(req, status, body), nil
			})
		},
	}
	kube, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		panic(err)
	}
	return &kubeclient.Clients{Kube: kube}, &calls
}

func externalClient(body string) (*http.Client, *int) {
	calls := 0
	return &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return testHTTPResponse(req, http.StatusOK, body), nil
	})}, &calls
}

func scalarJSON(value string) string {
	raw, _ := json.Marshal(map[string]any{
		"status": "success",
		"data":   map[string]any{"resultType": "scalar", "result": []any{1700000000, value}},
	})
	return string(raw)
}

func withPrometheusClient(t *testing.T, client *http.Client) {
	t.Helper()
	old := prometheusHTTPClient
	prometheusHTTPClient = client
	t.Cleanup(func() { prometheusHTTPClient = old })
}

func TestPrometheusAPIRequestPrefersInClusterPrometheus(t *testing.T) {
	t.Setenv("PROMETHEUS_URL", "http://external.test")
	external, externalCalls := externalClient(scalarJSON("external"))
	withPrometheusClient(t, external)
	clients, clusterCalls := inClusterClient(http.StatusOK, scalarJSON("in-cluster"))

	body, err := prometheusAPIRequest(context.Background(), clients, "/api/v1/query", url.Values{"query": {"up"}})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !strings.Contains(string(body), "in-cluster") || *clusterCalls != 1 || *externalCalls != 0 {
		t.Fatalf("in-cluster Prometheus must take priority over PROMETHEUS_URL: body=%s cluster=%d external=%d", body, *clusterCalls, *externalCalls)
	}
}

func TestPrometheusAPIRequestFallsBackToExternalWhenComponentMissing(t *testing.T) {
	t.Setenv("PROMETHEUS_URL", "http://external.test")
	external, externalCalls := externalClient(scalarJSON("external"))
	withPrometheusClient(t, external)
	clients, _ := inClusterClient(http.StatusNotFound, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404,"message":"services \"rancher-monitoring-prometheus\" not found"}`)

	body, err := prometheusAPIRequest(context.Background(), clients, "/api/v1/query", url.Values{"query": {"up"}})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !strings.Contains(string(body), "external") || *externalCalls != 1 {
		t.Fatalf("missing in-cluster Prometheus must fall back to PROMETHEUS_URL: body=%s external=%d", body, *externalCalls)
	}
}

func TestPrometheusAPIRequestDoesNotHideInClusterPermissionErrors(t *testing.T) {
	t.Setenv("PROMETHEUS_URL", "http://external.test")
	external, externalCalls := externalClient(scalarJSON("external"))
	withPrometheusClient(t, external)
	clients, _ := inClusterClient(http.StatusForbidden, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403}`)

	_, err := prometheusAPIRequest(context.Background(), clients, "/api/v1/query", url.Values{"query": {"up"}})
	if err == nil || *externalCalls != 0 {
		t.Fatalf("permission errors must not fall back to an external Prometheus: err=%v external=%d", err, *externalCalls)
	}
}

func TestMonitoringOverviewRequiresComponentOrExternalPrometheus(t *testing.T) {
	t.Setenv("PROMETHEUS_URL", "")
	clients := &kubeclient.Clients{Kube: fake.NewSimpleClientset(), Dynamic: nil}
	_, err := monitoringOverviewWithClients(context.Background(), clients, "1h", nil, false)
	if err == nil || !strings.Contains(err.Error(), "未安装") {
		t.Fatalf("overview without component and PROMETHEUS_URL must explain the precondition: %v", err)
	}
}

func TestProjectMonitoringOverviewScopesQueriesToProject(t *testing.T) {
	t.Setenv("PROMETHEUS_URL", "http://prometheus.test")
	var mu sync.Mutex
	queries := make([]string, 0)
	withPrometheusClient(t, &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		query := req.URL.Query().Get("query")
		mu.Lock()
		queries = append(queries, query)
		mu.Unlock()
		if req.URL.Path != "/api/v1/query" {
			return testHTTPResponse(req, http.StatusOK, `{"status":"success","data":{"resultType":"matrix","result":[]}}`), nil
		}
		if strings.HasPrefix(query, "count(kube_pod_info") {
			return testHTTPResponse(req, http.StatusOK, scalarJSON("7")), nil
		}
		if strings.HasPrefix(query, "sum(rate(container_cpu_usage_seconds_total{namespace=~\"team-a|team-b\", container") {
			return testHTTPResponse(req, http.StatusOK, scalarJSON("0.5")), nil
		}
		if strings.HasPrefix(query, "sum(container_memory_working_set_bytes{namespace=~\"team-a|team-b\", container") {
			return testHTTPResponse(req, http.StatusOK, scalarJSON("100")), nil
		}
		return testHTTPResponse(req, http.StatusOK, promVectorJSONMulti([]map[string]any{
			{"metric": map[string]string{"namespace": "team-a", "pod": "web-1"}, "value": []any{1700000000, "0.25"}},
			{"metric": map[string]string{"namespace": "outside"}, "value": []any{1700000000, "9"}},
		})), nil
	})})

	overview, err := monitoringOverviewWithClients(context.Background(), nil, "1h", map[string]bool{"team-a": true, "team-b": true}, true)
	if err != nil {
		t.Fatalf("project overview: %v", err)
	}
	if overview["restricted"] != true || overview["scope"] != "project" {
		t.Fatalf("overview must be marked as project scoped: %#v", overview["restricted"])
	}
	kpis := overview["kpis"].(map[string]any)
	for _, key := range []string{"cpuPercent", "memoryPercent", "diskPercent", "networkReceiveBytes", "nodes"} {
		if value, exists := kpis[key]; !exists || value != nil {
			t.Fatalf("cluster-level KPI %s must be null for project users, got %#v", key, value)
		}
	}
	if kpis["pods"] != float64(7) || kpis["projectCPU"] != 0.5 || kpis["projectMemory"] != float64(100) {
		t.Fatalf("project kpis = %#v", kpis)
	}
	unavailable := overview["unavailable"].([]string)
	if len(unavailable) != 5 {
		t.Fatalf("unavailable = %#v", unavailable)
	}
	rows := overview["namespaces"].([]map[string]any)
	if len(rows) != 1 || rows[0]["name"] != "team-a" {
		t.Fatalf("namespaces outside the project must be dropped: %#v", rows)
	}
	mu.Lock()
	joined := strings.Join(queries, "\n")
	mu.Unlock()
	if strings.Contains(joined, "query_range") || strings.Contains(joined, "node_cpu_seconds_total") {
		t.Fatalf("project overview must not run cluster-level queries: %s", joined)
	}
	for _, query := range queries {
		if !strings.Contains(query, `namespace=~"team-a|team-b"`) {
			t.Fatalf("query is not scoped to the project namespaces: %s", query)
		}
	}
}

func TestPrometheusNamespaceSelectorRejectsInvalidNames(t *testing.T) {
	selector := prometheusNamespaceSelector(map[string]bool{"team-b": true, "team-a": true, ".*": true, "": true})
	if selector != "team-a|team-b" {
		t.Fatalf("selector = %q", selector)
	}
}
