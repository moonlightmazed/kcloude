package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	kubeclient "kcloude/kcloude-common/k8s"
)

func TestPrometheusQueryRangeParsesMatrixAndScalar(t *testing.T) {
	oldClient := prometheusHTTPClient
	defer func() { prometheusHTTPClient = oldClient }()
	prometheusHTTPClient = &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		query := req.URL.Query().Get("query")
		switch {
		case query == "bad_expr":
			return testHTTPResponse(req, http.StatusBadRequest, `{"status":"error","error":"parse error"}`), nil
		case req.URL.Path == "/api/v1/query" && query == "scalar_expr":
			return testHTTPResponse(req, http.StatusOK, `{"status":"success","data":{"resultType":"scalar","result":[1700000000,"42.5"]}}`), nil
		case req.URL.Path == "/api/v1/query":
			return testHTTPResponse(req, http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"instance":"a"},"value":[1700000000,"0.91"]},{"metric":{"instance":"b"},"value":[1700000000,"1.2"]}]}}`), nil
		case req.URL.Path == "/api/v1/query_range":
			if got := req.URL.Query().Get("start"); got != "1700000000" {
				t.Errorf("start = %q", got)
			}
			if got := req.URL.Query().Get("end"); got != "1700000600" {
				t.Errorf("end = %q", got)
			}
			if got := req.URL.Query().Get("step"); got != "60" {
				t.Errorf("step = %q", got)
			}
			return testHTTPResponse(req, http.StatusOK, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"namespace":"team-a"},"values":[[1700000000,"10"],[1700000060,"20"]]}]}}`), nil
		default:
			return testHTTPResponse(req, http.StatusNotFound, `{"status":"error","error":"not found"}`), nil
		}
	})}
	t.Setenv("PROMETHEUS_URL", "http://prometheus.test")

	ctx := context.Background()
	vector, err := prometheusQuery(ctx, nil, "up", time.Unix(1700000000, 0))
	if err != nil {
		t.Fatalf("vector query: %v", err)
	}
	if vector.ResultType != "vector" || len(vector.Series) != 2 || vector.Series[1].Value != 1.2 {
		t.Fatalf("vector result = %#v", vector)
	}
	scalar, err := prometheusQuery(ctx, nil, "scalar_expr", time.Time{})
	if err != nil {
		t.Fatalf("scalar query: %v", err)
	}
	if scalar.ResultType != "scalar" || scalar.Scalar == nil || *scalar.Scalar != 42.5 {
		t.Fatalf("scalar result = %#v", scalar)
	}
	matrix, err := prometheusQueryRange(ctx, nil, "range_expr", time.Unix(1700000000, 0), time.Unix(1700000600, 0), time.Minute)
	if err != nil {
		t.Fatalf("range query: %v", err)
	}
	if matrix.ResultType != "matrix" || len(matrix.RangeSeries) != 1 || len(matrix.RangeSeries[0].Values) != 2 {
		t.Fatalf("matrix result = %#v", matrix)
	}
	if _, err := prometheusQuery(ctx, nil, "bad_expr", time.Time{}); err == nil || !strings.Contains(err.Error(), "Prometheus 查询失败") {
		t.Fatalf("bad query error = %v", err)
	}
}

func TestClusterServiceQueryClientsOnlyUsesPlatformIdentityForRestrictedCallers(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SVC_CLUSTER", "http://127.0.0.1:1")
	caller := &kubeclient.Clients{}
	// 不受限的调用者（管理员、集群成员）保持用户身份，由下游 Kubernetes RBAC 判定。
	got, err := clusterServiceQueryClients(ctx, "orbstack", caller, map[string]bool{"kube-system": true}, false)
	if err != nil || got != caller {
		t.Fatalf("unrestricted caller clients = %p, err = %v", got, err)
	}
	if _, err := clusterServiceQueryClients(ctx, "orbstack", caller, map[string]bool{}, true); err == nil {
		t.Fatal("restricted caller without namespaces must be rejected")
	}
	platform, err := clusterServiceQueryClients(ctx, "orbstack", caller, map[string]bool{"p5-obs-test": true}, true)
	if err != nil {
		t.Fatalf("restricted caller: %v", err)
	}
	if platform == caller || platform == nil || platform.Kube == nil {
		t.Fatalf("restricted caller must use platform clients, got %p", platform)
	}
}

func TestHideComponentOverridesOnlyForProjectScopedComponents(t *testing.T) {
	components := map[string]any{
		"monitoring": map[string]any{"installed": true, "userOverrides": map[string]any{"alertmanager.config": "secret"}},
		"logging":    map[string]any{"installed": false},
	}
	hideComponentOverrides(components)
	monitoring := components["monitoring"].(map[string]any)
	if _, kept := monitoring["userOverrides"]; kept {
		t.Fatal("cluster-level override values must not be exposed to project-scoped callers")
	}
	if monitoring["installed"] != true {
		t.Fatalf("other status fields must be kept: %#v", monitoring)
	}
}

func TestFilterPrometheusResultForNamespacesDropsUnscopedAggregates(t *testing.T) {
	result := promQLResult{
		ResultType: "vector",
		Series: []promSeries{
			{Labels: map[string]string{"namespace": "team-a", "pod": "api-1"}, Value: 1},
			{Labels: map[string]string{"namespace": "team-b", "pod": "web-1"}, Value: 2},
			{Labels: map[string]string{"pod": "no-namespace"}, Value: 3},
		},
		RangeSeries: []promRangeSeries{
			{Labels: map[string]string{"namespace": "team-a"}, Values: [][2]any{{1700000000, "1"}}},
			{Labels: map[string]string{"namespace": "team-b"}, Values: [][2]any{{1700000000, "2"}}},
			{Labels: map[string]string{"pod": "no-namespace"}, Values: [][2]any{{1700000000, "3"}}},
		},
	}
	filtered := filterPrometheusResultForNamespaces(result, map[string]bool{"team-a": true}, true)
	if len(filtered.Series) != 1 || filtered.Series[0].Labels["namespace"] != "team-a" {
		t.Fatalf("filtered series = %#v", filtered.Series)
	}
	if len(filtered.RangeSeries) != 1 || filtered.RangeSeries[0].Labels["namespace"] != "team-a" {
		t.Fatalf("filtered range series = %#v", filtered.RangeSeries)
	}
	all := filterPrometheusResultForNamespaces(result, nil, false)
	if len(all.Series) != 3 || len(all.RangeSeries) != 3 {
		t.Fatalf("unrestricted result changed: %#v", all)
	}
}

func TestMonitoringOverviewUsesRealNodeNamespaceAndWorkloadQueries(t *testing.T) {
	oldClient := prometheusHTTPClient
	defer func() { prometheusHTTPClient = oldClient }()
	var mu sync.Mutex
	queries := make([]string, 0, 20)
	prometheusHTTPClient = &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		query := req.URL.Query().Get("query")
		mu.Lock()
		queries = append(queries, req.URL.Path+"|"+query)
		mu.Unlock()
		if req.URL.Path == "/api/v1/query_range" {
			return testHTTPResponse(req, http.StatusOK, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"namespace":"team-a"},"values":[[1700000000,"10"],[1700000060,"20"]]}]}}`), nil
		}
		switch {
		case strings.Contains(query, "node_cpu_seconds_total"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSON(map[string]string{}, "25")), nil
		case strings.Contains(query, "node_memory_MemAvailable_bytes"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSON(map[string]string{}, "40")), nil
		case strings.Contains(query, "node_filesystem_avail_bytes"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSON(map[string]string{}, "50")), nil
		case strings.Contains(query, "node_network_receive_bytes_total"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSON(map[string]string{}, "1024")), nil
		case strings.Contains(query, "kube_node_info"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSON(map[string]string{}, "3")), nil
		case strings.Contains(query, "kube_pod_info"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSON(map[string]string{}, "12")), nil
		case strings.Contains(query, "sum by (namespace)") && strings.Contains(query, "container_memory_working_set_bytes"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSONMulti([]map[string]any{
				{"metric": map[string]string{"namespace": "team-a"}, "value": []any{1700000000, "2097152"}},
				{"metric": map[string]string{"namespace": "team-b"}, "value": []any{1700000000, "1048576"}},
			})), nil
		case strings.Contains(query, "sum by (namespace)") && strings.Contains(query, "container_cpu_usage_seconds_total"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSONMulti([]map[string]any{
				{"metric": map[string]string{"namespace": "team-a"}, "value": []any{1700000000, "0.3"}},
				{"metric": map[string]string{"namespace": "team-b"}, "value": []any{1700000000, "0.7"}},
			})), nil
		case strings.Contains(query, "container_memory_working_set_bytes"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSONMulti([]map[string]any{
				{"metric": map[string]string{"namespace": "team-a", "pod": "api-1"}, "value": []any{1700000000, "1048576"}},
				{"metric": map[string]string{"namespace": "team-b", "pod": "web-1"}, "value": []any{1700000000, "2097152"}},
			})), nil
		case strings.Contains(query, "container_cpu_usage_seconds_total"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSONMulti([]map[string]any{
				{"metric": map[string]string{"namespace": "team-a", "pod": "api-1"}, "value": []any{1700000000, "0.2"}},
				{"metric": map[string]string{"namespace": "team-b", "pod": "web-1"}, "value": []any{1700000000, "0.6"}},
			})), nil
		default:
			t.Errorf("unexpected Prometheus query: %s?%s", req.URL.Path, req.URL.RawQuery)
			return testHTTPResponse(req, http.StatusNotFound, `{"status":"error","error":"unexpected query"}`), nil
		}
	})}
	t.Setenv("PROMETHEUS_URL", "http://prometheus.test")

	overview, err := monitoringOverviewWithClients(context.Background(), nil, "1h", nil, false)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	kpis := overview["kpis"].(map[string]any)
	if kpis["cpuPercent"] != 25.0 || kpis["memoryPercent"] != 40.0 || kpis["diskPercent"] != 50.0 {
		t.Fatalf("resource kpis = %#v", kpis)
	}
	if kpis["nodes"] != float64(3) || kpis["pods"] != float64(12) || kpis["networkReceiveBytes"] != 1024.0 {
		t.Fatalf("cluster kpis = %#v", kpis)
	}
	namespaces := overview["namespaces"].([]map[string]any)
	if len(namespaces) != 2 || namespaces[0]["name"] != "team-b" || namespaces[0]["cpuCores"] != 0.7 {
		t.Fatalf("namespaces = %#v", namespaces)
	}
	workloads := overview["workloads"].([]map[string]any)
	if len(workloads) != 2 || workloads[0]["pod"] != "web-1" || workloads[0]["cpuCores"] != 0.6 {
		t.Fatalf("workloads = %#v", workloads)
	}
	sparklines := overview["sparklines"].(map[string]any)
	cpuSparkline := sparklines["cpuPercent"].([]float64)
	if len(cpuSparkline) != 2 || cpuSparkline[0] != 10 || cpuSparkline[1] != 20 {
		t.Fatalf("cpu sparkline = %#v", cpuSparkline)
	}
	mu.Lock()
	joined := strings.Join(queries, "\n")
	mu.Unlock()
	for _, expected := range []string{
		"node_cpu_seconds_total", "node_memory_MemAvailable_bytes", "kube_pod_info",
		"container_cpu_usage_seconds_total", "sum by (namespace)", "query_range",
	} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("Prometheus queries missing %q:\n%s", expected, joined)
		}
	}
}

func TestMonitoringQueryRejectsMissingOrInvalidTimeRange(t *testing.T) {
	if _, err := parseOverviewRange("2h"); err == nil {
		t.Fatal("overview range 2h must be rejected")
	}
	if _, err := parseMonitoringRange("8d"); err == nil {
		t.Fatal("query range over 7d must be rejected")
	}
	if _, err := parsePrometheusTime("not-a-time"); err == nil {
		t.Fatal("bad time must be rejected")
	}
	if _, err := parsePrometheusStep("0s"); err == nil {
		t.Fatal("zero step must be rejected")
	}
	if _, err := prometheusQuery(context.Background(), nil, "", time.Time{}); err == nil {
		t.Fatal("empty expression must be rejected")
	}
}

func TestMonitoringOverviewFallsBackToKubeStateMetricsWhenUsageMissing(t *testing.T) {
	oldClient := prometheusHTTPClient
	defer func() { prometheusHTTPClient = oldClient }()
	prometheusHTTPClient = &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		query := req.URL.Query().Get("query")
		if req.URL.Path == "/api/v1/query_range" {
			return testHTTPResponse(req, http.StatusOK, `{"status":"success","data":{"resultType":"matrix","result":[]}}`), nil
		}
		switch {
		case strings.Contains(query, "container_cpu_usage_seconds_total"), strings.Contains(query, "container_memory_working_set_bytes"):
			return testHTTPResponse(req, http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[]}}`), nil
		case strings.Contains(query, "kube_pod_container_resource_requests") && strings.Contains(query, "sum by (namespace, pod)") && strings.Contains(query, `resource="cpu"`):
			return testHTTPResponse(req, http.StatusOK, promVectorJSONMulti([]map[string]any{
				{"metric": map[string]string{"namespace": "team-a", "pod": "api-0"}, "value": []any{1700000000, "0.2"}},
				{"metric": map[string]string{"namespace": "team-b", "pod": "web-0"}, "value": []any{1700000000, "0.6"}},
			})), nil
		case strings.Contains(query, "kube_pod_container_resource_requests") && strings.Contains(query, "sum by (namespace, pod)") && strings.Contains(query, `resource="memory"`):
			return testHTTPResponse(req, http.StatusOK, promVectorJSONMulti([]map[string]any{
				{"metric": map[string]string{"namespace": "team-a", "pod": "api-0"}, "value": []any{1700000000, "1048576"}},
				{"metric": map[string]string{"namespace": "team-b", "pod": "web-0"}, "value": []any{1700000000, "2097152"}},
			})), nil
		case strings.Contains(query, "kube_pod_container_resource_requests") && strings.Contains(query, `resource="cpu"`):
			return testHTTPResponse(req, http.StatusOK, promVectorJSONMulti([]map[string]any{
				{"metric": map[string]string{"namespace": "team-a"}, "value": []any{1700000000, "0.4"}},
			})), nil
		case strings.Contains(query, "kube_pod_container_resource_requests") && strings.Contains(query, `resource="memory"`):
			return testHTTPResponse(req, http.StatusOK, promVectorJSONMulti([]map[string]any{
				{"metric": map[string]string{"namespace": "team-a"}, "value": []any{1700000000, "4194304"}},
			})), nil
		case strings.Contains(query, "kube_node_info"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSON(map[string]string{}, "1")), nil
		case strings.Contains(query, "kube_pod_info"):
			return testHTTPResponse(req, http.StatusOK, promVectorJSON(map[string]string{}, "2")), nil
		default:
			return testHTTPResponse(req, http.StatusOK, promVectorJSON(map[string]string{}, "0")), nil
		}
	})}
	t.Setenv("PROMETHEUS_URL", "http://prometheus.test")
	overview, err := monitoringOverviewWithClients(context.Background(), nil, "1h", nil, false)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if overview["resourceMetricSource"] != "requests" {
		t.Fatalf("metric source = %#v", overview["resourceMetricSource"])
	}
	namespaces := overview["namespaces"].([]map[string]any)
	if len(namespaces) != 1 || namespaces[0]["name"] != "team-a" || namespaces[0]["cpuCores"] != 0.4 || namespaces[0]["memoryBytes"] != 4194304.0 {
		t.Fatalf("namespaces = %#v", namespaces)
	}
	workloads := overview["workloads"].([]map[string]any)
	if len(workloads) != 2 || workloads[0]["pod"] != "web-0" {
		t.Fatalf("workloads = %#v", workloads)
	}
}

func TestQueryKubernetesPrometheusUsesServiceProxy(t *testing.T) {
	t.Setenv("PROMETHEUS_URL", "")
	var seenPath string
	var seenQuery url.Values
	restConfig := &rest.Config{
		Host: "http://cluster.test",
		WrapTransport: func(_ http.RoundTripper) http.RoundTripper {
			return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				seenPath = req.URL.EscapedPath()
				seenQuery = req.URL.Query()
				return testHTTPResponse(req, http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[]}}`), nil
			})
		},
	}
	kube, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		t.Fatalf("kube client: %v", err)
	}
	clients := &kubeclient.Clients{Kube: kube}
	body, err := queryKubernetesPrometheus(context.Background(), clients, "/api/v1/query", map[string]string{"query": "up"})
	if err != nil {
		t.Fatalf("proxy query: %v", err)
	}
	if !strings.Contains(string(body), `"status":"success"`) {
		t.Fatalf("proxy body = %s", body)
	}
	if !strings.HasPrefix(seenPath, "/api/v1/namespaces/cattle-monitoring-system/services/http:rancher-monitoring-prometheus:9090/proxy/api/v1/query") {
		t.Fatalf("proxy path = %q", seenPath)
	}
	if seenQuery.Get("query") != "up" {
		t.Fatalf("proxy query = %#v", seenQuery)
	}
}

func testHTTPResponse(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func promVectorJSON(labels map[string]string, value string) string {
	return promVectorJSONMulti([]map[string]any{
		{"metric": labels, "value": []any{1700000000, value}},
	})
}

func promVectorJSONMulti(items []map[string]any) string {
	raw, _ := json.Marshal(map[string]any{
		"status": "success",
		"data": map[string]any{
			"resultType": "vector",
			"result":     items,
		},
	})
	return string(raw)
}
