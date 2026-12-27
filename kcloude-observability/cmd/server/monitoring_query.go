package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"

	"kcloude/kcloude-common/config"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

const (
	monitoringPrometheusService   = "rancher-monitoring-prometheus"
	monitoringAlertmanagerService = "rancher-monitoring-alertmanager"
	monitoringGrafanaService      = "rancher-monitoring-grafana"
	monitoringPrometheusPort      = "9090"
	monitoringMaximumQueryRange   = 7 * 24 * time.Hour
)

type promQLResult struct {
	ResultType  string            `json:"resultType"`
	Series      []promSeries      `json:"series,omitempty"`
	RangeSeries []promRangeSeries `json:"rangeSeries,omitempty"`
	Scalar      *float64          `json:"scalar,omitempty"`
}

type promRangeSeries struct {
	Labels map[string]string `json:"labels"`
	Values [][2]any          `json:"values"`
}

func registerMonitoringQueryRoutes(h *server.Hertz) {
	h.GET("/api/observability/monitoring/query", monitoringQueryHandler)
	h.GET("/api/observability/monitoring/query_range", monitoringQueryRangeHandler)
	h.GET("/api/observability/monitoring/overview", monitoringOverviewHandler)
}

func monitoringQueryHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	expr := strings.TrimSpace(string(c.Query("query")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	if expr == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 PromQL 查询表达式")
		return
	}
	at, err := parsePrometheusTime(string(c.Query("time")))
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	result, err := prometheusQuery(requestCtx, clients, expr, at)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	allowed, restricted := middleware.NamespaceScopeFromRequest(c)
	result = filterPrometheusResultForNamespaces(result, allowed, restricted)
	response.OK(c, result)
}

func monitoringQueryRangeHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	expr := strings.TrimSpace(string(c.Query("query")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	if expr == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 PromQL 查询表达式")
		return
	}
	start, err := parsePrometheusTime(string(c.Query("start")))
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "start 无效: "+err.Error())
		return
	}
	end, err := parsePrometheusTime(string(c.Query("end")))
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "end 无效: "+err.Error())
		return
	}
	step, err := parsePrometheusStep(string(c.Query("step")))
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "step 无效: "+err.Error())
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	result, err := prometheusQueryRange(requestCtx, clients, expr, start, end, step)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	allowed, restricted := middleware.NamespaceScopeFromRequest(c)
	result = filterPrometheusResultForNamespaces(result, allowed, restricted)
	response.OK(c, result)
}

func monitoringOverviewHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	rangeName := strings.TrimSpace(string(c.Query("range")))
	if rangeName == "" {
		rangeName = "1h"
	}
	if _, err := parseOverviewRange(rangeName); err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	allowed, restricted := middleware.NamespaceScopeFromRequest(c)
	// namespace / pod 参数把排名表收窄到某个命名空间或工作负载（例如工作负载详情页的 Pod 资源指标）。
	namespace := strings.TrimSpace(string(c.Query("namespace")))
	pod := strings.TrimSpace(string(c.Query("pod")))
	if restricted && namespace != "" && !allowed[namespace] {
		response.Fail(c, http.StatusForbidden, "当前账号无权访问命名空间 "+namespace)
		return
	}
	queryClients, err := clusterServiceQueryClients(requestCtx, cluster, clients, allowed, restricted)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	overview, err := monitoringOverviewWithClients(requestCtx, queryClients, rangeName, allowed, restricted)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	if namespace != "" || pod != "" {
		overview["namespaces"] = filterOverviewRows(overview["namespaces"], "name", namespace)
		overview["workloads"] = filterOverviewWorkloads(overview["workloads"], namespace, pod)
		overview["namespaceFilter"] = namespace
		overview["podFilter"] = pod
	}
	response.OK(c, overview)
}

func filterOverviewRows(raw any, key, value string) any {
	rows, _ := raw.([]map[string]any)
	if value == "" {
		return rows
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if text, _ := row[key].(string); text == value {
			out = append(out, row)
		}
	}
	return out
}

func filterOverviewWorkloads(raw any, namespace, pod string) any {
	rows, _ := raw.([]map[string]any)
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		rowNamespace, _ := row["namespace"].(string)
		rowPod, _ := row["pod"].(string)
		if namespace != "" && rowNamespace != namespace {
			continue
		}
		if pod != "" && rowPod != pod {
			continue
		}
		out = append(out, row)
	}
	return out
}

func queryKubernetesPrometheus(ctx context.Context, clients *kubeclient.Clients, path string, params map[string]string) ([]byte, error) {
	if clients == nil || clients.Kube == nil {
		return nil, fmt.Errorf("Kubernetes 客户端不可用")
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	body, err := clients.Kube.CoreV1().Services(monitoringNamespace).ProxyGet(
		"http", monitoringPrometheusService, monitoringPrometheusPort, path, params,
	).DoRaw(ctx)
	if err != nil {
		if apierrors.IsForbidden(err) {
			return nil, fmt.Errorf("当前账号无权访问集群内 Prometheus（需要集群成员或更高权限）: %w", err)
		}
		return nil, fmt.Errorf("查询集群内 Prometheus 失败: %w", err)
	}
	return body, nil
}

// clusterServiceQueryClients 返回访问 Prometheus、Alertmanager 这类集群级服务所用的身份。
// 下游 Kubernetes RBAC 表达不了命名空间范围：集群成员经 view 聚合角色可以直接访问，继续以用户身份访问；
// Project 受限用户没有该权限，改由平台身份访问，再按其可访问的命名空间过滤或校验，与告警事件、日志中心的口径一致。
// 只允许用于平台预先定义、按命名空间收窄的查询；用户自定义的 PromQL 不能走这里。
func clusterServiceQueryClients(ctx context.Context, cluster string, clients *kubeclient.Clients, allowed map[string]bool, restricted bool) (*kubeclient.Clients, error) {
	if !restricted {
		return clients, nil
	}
	if len(allowed) == 0 {
		return nil, fmt.Errorf("当前账号尚未绑定任何命名空间")
	}
	return kubeclient.ClientsForCluster(ctx, cluster)
}

// hideComponentOverrides 对 Project 受限用户隐藏组件的用户覆盖值。覆盖值是集群级配置
// （例如 Alertmanager 路由，可能包含接收器的凭据），不属于 Project 范围。
func hideComponentOverrides(components map[string]any) {
	for _, value := range components {
		if component, ok := value.(map[string]any); ok {
			delete(component, "userOverrides")
		}
	}
}

func prometheusQuery(ctx context.Context, clients *kubeclient.Clients, expr string, at time.Time) (promQLResult, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return promQLResult{}, fmt.Errorf("PromQL 查询表达式为空")
	}
	params := url.Values{"query": []string{expr}}
	if !at.IsZero() {
		params.Set("time", strconv.FormatInt(at.Unix(), 10))
	}
	body, err := prometheusAPIRequest(ctx, clients, "/api/v1/query", params)
	if err != nil {
		return promQLResult{}, err
	}
	return parsePromQLResponse(body)
}

func prometheusQueryRange(ctx context.Context, clients *kubeclient.Clients, expr string, start, end time.Time, step time.Duration) (promQLResult, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return promQLResult{}, fmt.Errorf("PromQL 查询表达式为空")
	}
	if start.IsZero() || end.IsZero() {
		return promQLResult{}, fmt.Errorf("查询时间范围不能为空")
	}
	if !end.After(start) {
		return promQLResult{}, fmt.Errorf("end 必须晚于 start")
	}
	if end.Sub(start) > monitoringMaximumQueryRange {
		return promQLResult{}, fmt.Errorf("查询时间范围不能超过 7 天")
	}
	if step < time.Second {
		return promQLResult{}, fmt.Errorf("step 不能小于 1s")
	}
	params := url.Values{
		"query": []string{expr},
		"start": []string{strconv.FormatInt(start.Unix(), 10)},
		"end":   []string{strconv.FormatInt(end.Unix(), 10)},
		"step":  []string{strconv.FormatInt(int64(step.Seconds()), 10)},
	}
	body, err := prometheusAPIRequest(ctx, clients, "/api/v1/query_range", params)
	if err != nil {
		return promQLResult{}, err
	}
	return parsePromQLResponse(body)
}

func prometheusAPIRequest(ctx context.Context, clients *kubeclient.Clients, path string, params url.Values) ([]byte, error) {
	// 集群内 Monitoring 自带的 Prometheus 优先；只有它不可用（组件未安装）且配置了
	// PROMETHEUS_URL 时，才回退到外部 Prometheus。
	if clients != nil && clients.Kube != nil {
		proxyParams := map[string]string{}
		for key, values := range params {
			if len(values) > 0 {
				proxyParams[key] = values[0]
			}
		}
		body, err := queryKubernetesPrometheus(ctx, clients, path, proxyParams)
		if err == nil {
			return body, nil
		}
		if external := externalPrometheusURL(); external != "" && apierrors.IsNotFound(err) {
			return externalPrometheusRequest(ctx, external, path, params)
		}
		return nil, err
	}
	if external := externalPrometheusURL(); external != "" {
		return externalPrometheusRequest(ctx, external, path, params)
	}
	return nil, fmt.Errorf("Monitoring 组件未安装，且未配置 PROMETHEUS_URL")
}

func externalPrometheusURL() string {
	return strings.TrimRight(strings.TrimSpace(config.Get("PROMETHEUS_URL", "")), "/")
}

func externalPrometheusRequest(ctx context.Context, external, path string, params url.Values) ([]byte, error) {
	base, err := url.Parse(external)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("PROMETHEUS_URL 无效")
	}
	if base.User != nil {
		return nil, fmt.Errorf("PROMETHEUS_URL 不允许包含用户名或密码")
	}
	base.Path = strings.TrimRight(base.Path, "/") + path
	base.RawQuery = params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("构造 Prometheus 查询失败")
	}
	resp, err := prometheusHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 Prometheus 失败: %w", err)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if readErr != nil {
		return nil, fmt.Errorf("读取 Prometheus 响应失败: %w", readErr)
	}
	if resp.StatusCode >= 300 {
		var failure struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if json.Unmarshal(body, &failure) == nil && failure.Status == "error" && strings.TrimSpace(failure.Error) != "" {
			return nil, fmt.Errorf("Prometheus 查询失败: %s", strings.TrimSpace(failure.Error))
		}
		return nil, fmt.Errorf("Prometheus 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func parsePromQLResponse(body []byte) (promQLResult, error) {
	var parsed struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return promQLResult{}, fmt.Errorf("解析 Prometheus 响应失败: %w", err)
	}
	if parsed.Status != "success" {
		return promQLResult{}, fmt.Errorf("Prometheus 查询失败: %s", strings.TrimSpace(parsed.Error))
	}
	result := promQLResult{ResultType: parsed.Data.ResultType}
	parseValue := func(raw any) (float64, bool) {
		switch typed := raw.(type) {
		case string:
			value, err := strconv.ParseFloat(typed, 64)
			return value, err == nil
		case float64:
			return typed, true
		case json.Number:
			value, err := typed.Float64()
			return value, err == nil
		default:
			value, err := strconv.ParseFloat(fmt.Sprint(raw), 64)
			return value, err == nil
		}
	}
	switch parsed.Data.ResultType {
	case "scalar", "string":
		var arr []any
		if err := json.Unmarshal(parsed.Data.Result, &arr); err != nil {
			return promQLResult{}, fmt.Errorf("解析 Prometheus 标量失败: %w", err)
		}
		if len(arr) >= 2 {
			if value, ok := parseValue(arr[1]); ok {
				result.Scalar = &value
				return result, nil
			}
		}
		return result, nil
	case "vector":
		var list []struct {
			Metric map[string]string `json:"metric"`
			Value  []any             `json:"value"`
		}
		if err := json.Unmarshal(parsed.Data.Result, &list); err != nil {
			return promQLResult{}, fmt.Errorf("解析 Prometheus 向量失败: %w", err)
		}
		result.Series = make([]promSeries, 0, len(list))
		for _, item := range list {
			if len(item.Value) < 2 {
				continue
			}
			if value, ok := parseValue(item.Value[1]); ok {
				result.Series = append(result.Series, promSeries{Labels: item.Metric, Value: value})
			}
		}
		return result, nil
	case "matrix":
		var list []struct {
			Metric map[string]string `json:"metric"`
			Values [][]any           `json:"values"`
		}
		if err := json.Unmarshal(parsed.Data.Result, &list); err != nil {
			return promQLResult{}, fmt.Errorf("解析 Prometheus 矩阵失败: %w", err)
		}
		result.RangeSeries = make([]promRangeSeries, 0, len(list))
		for _, item := range list {
			values := make([][2]any, 0, len(item.Values))
			for _, pair := range item.Values {
				if len(pair) < 2 {
					continue
				}
				timestamp, _ := parseValue(pair[0])
				value, ok := parseValue(pair[1])
				if !ok {
					continue
				}
				values = append(values, [2]any{timestamp, value})
			}
			result.RangeSeries = append(result.RangeSeries, promRangeSeries{Labels: item.Metric, Values: values})
		}
		return result, nil
	default:
		return promQLResult{}, fmt.Errorf("不支持的 Prometheus 结果类型 %q", parsed.Data.ResultType)
	}
}

func filterPrometheusResultForNamespaces(result promQLResult, allowed map[string]bool, restricted bool) promQLResult {
	if !restricted {
		return result
	}
	filtered := promQLResult{ResultType: result.ResultType}
	if result.Scalar != nil {
		// 标量没有 namespace 标签，无法证明属于 Project 范围，因此对受限用户隐藏。
		filtered.Scalar = nil
	}
	for _, series := range result.Series {
		namespace := strings.TrimSpace(series.Labels["namespace"])
		if namespace != "" && allowed[namespace] {
			filtered.Series = append(filtered.Series, series)
		}
	}
	for _, series := range result.RangeSeries {
		namespace := strings.TrimSpace(series.Labels["namespace"])
		if namespace != "" && allowed[namespace] {
			filtered.RangeSeries = append(filtered.RangeSeries, series)
		}
	}
	return filtered
}

func parsePrometheusTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	if unix, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if unix <= 0 {
			return time.Time{}, fmt.Errorf("时间必须为正整数 Unix 秒")
		}
		return time.Unix(unix, 0), nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("时间必须为 RFC3339 或 Unix 秒")
}

func parsePrometheusStep(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Minute, nil
	}
	if seconds, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if seconds < 1 {
			return 0, fmt.Errorf("step 必须不小于 1s")
		}
		return time.Duration(seconds) * time.Second, nil
	}
	duration, err := time.ParseDuration(raw)
	if err != nil || duration < time.Second {
		return 0, fmt.Errorf("step 必须是有效 Go duration 且不小于 1s")
	}
	return duration, nil
}

func parseMonitoringRange(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Hour, nil
	}
	if strings.HasSuffix(raw, "d") {
		days, err := strconv.ParseFloat(strings.TrimSuffix(raw, "d"), 64)
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("时间范围无效")
		}
		duration := time.Duration(days * float64(24*time.Hour))
		if duration > monitoringMaximumQueryRange {
			return 0, fmt.Errorf("查询时间范围不能超过 7 天")
		}
		return duration, nil
	}
	duration, err := time.ParseDuration(raw)
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("时间范围无效")
	}
	if duration > monitoringMaximumQueryRange {
		return 0, fmt.Errorf("查询时间范围不能超过 7 天")
	}
	return duration, nil
}

func parseOverviewRange(raw string) (time.Duration, error) {
	switch strings.TrimSpace(raw) {
	case "", "1h":
		return time.Hour, nil
	case "6h":
		return 6 * time.Hour, nil
	case "24h":
		return 24 * time.Hour, nil
	default:
		return 0, fmt.Errorf("监控 Dashboard 时间范围仅支持 1h、6h、24h")
	}
}

func monitoringOverview(ctx context.Context, cluster, rangeRaw string, namespaces map[string]bool, restricted bool) (map[string]any, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	return monitoringOverviewWithClients(ctx, clients, rangeRaw, namespaces, restricted)
}

func monitoringOverviewWithClients(ctx context.Context, clients *kubeclient.Clients, rangeRaw string, namespaces map[string]bool, restricted bool) (map[string]any, error) {
	duration, err := parseOverviewRange(rangeRaw)
	if err != nil {
		return nil, err
	}
	source := "in-cluster"
	switch {
	case clients != nil && clients.Kube != nil:
		status, statusErr := queryComponentStatus(ctx, clients, "monitoring")
		if statusErr != nil {
			return nil, fmt.Errorf("读取 Monitoring 组件状态失败: %w", statusErr)
		}
		if installed, _ := status["installed"].(bool); !installed {
			if externalPrometheusURL() == "" {
				return nil, fmt.Errorf("Monitoring 组件未安装，请先通过可观测性堆栈安装；或配置 PROMETHEUS_URL 接入外部 Prometheus")
			}
			source = "external"
		}
	case externalPrometheusURL() != "":
		source = "external"
	default:
		return nil, fmt.Errorf("Monitoring 组件未安装，且未配置 PROMETHEUS_URL")
	}
	if restricted {
		return projectMonitoringOverview(ctx, clients, rangeRaw, duration, namespaces, source)
	}
	queries := map[string]string{
		"cpuPercent":          `100 * (1 - avg(rate(node_cpu_seconds_total{mode="idle"}[5m])))`,
		"memoryPercent":       `100 * (1 - sum(node_memory_MemAvailable_bytes) / sum(node_memory_MemTotal_bytes))`,
		"diskPercent":         `100 * (1 - sum(node_filesystem_avail_bytes{mountpoint="/"}) / sum(node_filesystem_size_bytes{mountpoint="/"}))`,
		"networkReceiveBytes": `sum(rate(node_network_receive_bytes_total[5m]))`,
		"nodes":               `count(kube_node_info)`,
		"pods":                `count(kube_pod_info)`,
		"namespaceCPU":        `sum by (namespace) (rate(container_cpu_usage_seconds_total{namespace!=""}[5m]))`,
		"namespaceMemory":     `sum by (namespace) (container_memory_working_set_bytes{namespace!=""})`,
		"workloadCPU":         `sum by (namespace, pod) (rate(container_cpu_usage_seconds_total{namespace!="", pod!=""}[5m]))`,
		"workloadMemory":      `sum by (namespace, pod) (container_memory_working_set_bytes{namespace!="", pod!=""})`,
	}
	results := make(map[string]promQLResult, len(queries))
	for key, expr := range queries {
		result, queryErr := prometheusQuery(ctx, clients, expr, time.Time{})
		if queryErr != nil {
			return nil, fmt.Errorf("查询监控指标 %s 失败: %w", key, queryErr)
		}
		results[key] = filterPrometheusResultForNamespaces(result, namespaces, restricted)
	}
	resourceMetricSource, results := withResourceRequestFallback(ctx, clients, results, namespaces, restricted)
	kpis := map[string]any{
		"cpuPercent":          promQLKPIValue(results["cpuPercent"]),
		"memoryPercent":       promQLKPIValue(results["memoryPercent"]),
		"diskPercent":         promQLKPIValue(results["diskPercent"]),
		"networkReceiveBytes": promQLKPIValue(results["networkReceiveBytes"]),
		"nodes":               promQLKPIValue(results["nodes"]),
		"pods":                promQLKPIValue(results["pods"]),
	}
	step := duration / 60
	if step < time.Minute {
		step = time.Minute
	}
	end := time.Now()
	start := end.Add(-duration)
	sparklines := map[string]any{}
	for _, item := range []struct {
		key  string
		expr string
	}{
		{"cpuPercent", queries["cpuPercent"]},
		{"memoryPercent", queries["memoryPercent"]},
		{"networkReceiveBytes", queries["networkReceiveBytes"]},
	} {
		series, queryErr := prometheusQueryRange(ctx, clients, item.expr, start, end, step)
		if queryErr != nil {
			return nil, fmt.Errorf("查询监控趋势 %s 失败: %w", item.key, queryErr)
		}
		series = filterPrometheusResultForNamespaces(series, namespaces, restricted)
		sparklines[item.key] = firstRangeValues(series)
	}
	namespaceRows, workloadRows := buildOverviewTables(results)
	overview := map[string]any{
		"available":            true,
		"source":               source,
		"restricted":           false,
		"range":                rangeRaw,
		"kpis":                 kpis,
		"sparklines":           sparklines,
		"namespaces":           namespaceRows,
		"workloads":            workloadRows,
		"resourceMetricSource": resourceMetricSource,
	}
	if components := overviewComponents(ctx, clients); components != nil {
		overview["components"] = components
	}
	return overview, nil
}

// withResourceRequestFallback 在使用量指标缺失时，改用资源请求量并返回实际使用的来源。
func withResourceRequestFallback(ctx context.Context, clients *kubeclient.Clients, results map[string]promQLResult, namespaces map[string]bool, restricted bool) (string, map[string]promQLResult) {
	resourceMetricSource := "usage"
	fallbackQueries := map[string]string{
		"namespaceCPU":    `sum by (namespace) (kube_pod_container_resource_requests{resource="cpu"})`,
		"namespaceMemory": `sum by (namespace) (kube_pod_container_resource_requests{resource="memory"})`,
		"workloadCPU":     `sum by (namespace, pod) (kube_pod_container_resource_requests{resource="cpu"})`,
		"workloadMemory":  `sum by (namespace, pod) (kube_pod_container_resource_requests{resource="memory"})`,
	}
	merged := map[string]promQLResult{}
	for key, result := range results {
		merged[key] = result
	}
	for key, expr := range fallbackQueries {
		if len(results[key].Series) > 0 {
			continue
		}
		result, queryErr := prometheusQuery(ctx, clients, expr, time.Time{})
		if queryErr != nil {
			continue
		}
		merged[key] = filterPrometheusResultForNamespaces(result, namespaces, restricted)
		resourceMetricSource = "requests"
	}
	return resourceMetricSource, merged
}

// projectMonitoringOverview 为 Project 受限用户返回 Project 范围内的指标。
// 节点、磁盘、网络等集群级指标没有命名空间标签，无法证明落在 Project 范围内，
// 因此返回 null 并通过 unavailable 说明，而不是伪装成 0。
func projectMonitoringOverview(ctx context.Context, clients *kubeclient.Clients, rangeRaw string, duration time.Duration, namespaces map[string]bool, source string) (map[string]any, error) {
	selector := prometheusNamespaceSelector(namespaces)
	if selector == "" {
		return nil, fmt.Errorf("当前账号尚未绑定任何命名空间")
	}
	queries := map[string]string{
		"projectCPU":           fmt.Sprintf(`sum(rate(container_cpu_usage_seconds_total{namespace=~"%s", container!=""}[5m]))`, selector),
		"projectMemory":        fmt.Sprintf(`sum(container_memory_working_set_bytes{namespace=~"%s", container!=""})`, selector),
		"projectCPURequest":    fmt.Sprintf(`sum(kube_pod_container_resource_requests{namespace=~"%s", resource="cpu"})`, selector),
		"projectMemoryRequest": fmt.Sprintf(`sum(kube_pod_container_resource_requests{namespace=~"%s", resource="memory"})`, selector),
		"projectPods":          fmt.Sprintf(`count(kube_pod_info{namespace=~"%s"})`, selector),
		"namespaceCPU":         fmt.Sprintf(`sum by (namespace) (rate(container_cpu_usage_seconds_total{namespace=~"%s", namespace!=""}[5m]))`, selector),
		"namespaceMemory":      fmt.Sprintf(`sum by (namespace) (container_memory_working_set_bytes{namespace=~"%s", namespace!=""})`, selector),
		"workloadCPU":          fmt.Sprintf(`sum by (namespace, pod) (rate(container_cpu_usage_seconds_total{namespace=~"%s", namespace!="", pod!=""}[5m]))`, selector),
		"workloadMemory":       fmt.Sprintf(`sum by (namespace, pod) (container_memory_working_set_bytes{namespace=~"%s", namespace!="", pod!=""})`, selector),
	}
	results := make(map[string]promQLResult, len(queries))
	for key, expr := range queries {
		result, queryErr := prometheusQuery(ctx, clients, expr, time.Time{})
		if queryErr != nil {
			return nil, fmt.Errorf("查询监控指标 %s 失败: %w", key, queryErr)
		}
		// 查询本身已经限定在 Project 命名空间内，Project 级 KPI 直接使用结果。
		results[key] = result
	}
	// 排名表仍按命名空间标签过滤，丢弃 Project 之外的序列。
	tableResults := map[string]promQLResult{}
	for _, key := range []string{"namespaceCPU", "namespaceMemory", "workloadCPU", "workloadMemory"} {
		tableResults[key] = filterPrometheusResultForNamespaces(results[key], namespaces, true)
	}
	resourceMetricSource, tableResults := withResourceRequestFallback(ctx, clients, tableResults, namespaces, true)
	cpu := promQLKPIValue(results["projectCPU"])
	memory := promQLKPIValue(results["projectMemory"])
	namespaceRows, workloadRows := buildOverviewTables(tableResults)
	overview := map[string]any{
		"available":   true,
		"source":      source,
		"restricted":  true,
		"scope":       "project",
		"range":       rangeRaw,
		"unavailable": restrictedUnavailableMetrics,
		"reason":      "节点、磁盘、网络等集群级指标不属于 Project 范围",
		"kpis": map[string]any{
			"cpuPercent": nil, "memoryPercent": nil, "diskPercent": nil,
			"networkReceiveBytes": nil, "nodes": nil,
			"pods":                 promQLKPIValue(results["projectPods"]),
			"projectCPU":           cpu,
			"projectMemory":        memory,
			"projectCPUPercent":    percentOf(cpu, promQLKPIValue(results["projectCPURequest"])),
			"projectMemoryPercent": percentOf(memory, promQLKPIValue(results["projectMemoryRequest"])),
		},
		"sparklines":           map[string]any{},
		"namespaces":           namespaceRows,
		"workloads":            workloadRows,
		"resourceMetricSource": resourceMetricSource,
	}
	if components := overviewComponents(ctx, clients); components != nil {
		hideComponentOverrides(components)
		overview["components"] = components
	}
	return overview, nil
}

func overviewComponents(ctx context.Context, clients *kubeclient.Clients) map[string]any {
	if clients == nil {
		return nil
	}
	components, err := queryObservabilityStacksWithClients(ctx, clients)
	if err != nil {
		return nil
	}
	return components
}

var restrictedUnavailableMetrics = []string{"cpuPercent", "memoryPercent", "diskPercent", "networkReceiveBytes", "nodes"}

func prometheusNamespaceSelector(namespaces map[string]bool) string {
	// 只接受合法的 DNS-1123 命名空间名，避免名字里的正则元字符扩大匹配范围。
	names := make([]string, 0, len(namespaces))
	for name := range namespaces {
		if name = strings.TrimSpace(name); name == "" || len(validation.IsDNS1123Label(name)) != 0 {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, "|")
}

func buildOverviewTables(results map[string]promQLResult) ([]map[string]any, []map[string]any) {
	namespaceMap := map[string]map[string]any{}
	for _, series := range results["namespaceCPU"].Series {
		name := strings.TrimSpace(series.Labels["namespace"])
		if name == "" {
			continue
		}
		entry := namespaceMap[name]
		if entry == nil {
			entry = map[string]any{"name": name, "cpuCores": 0.0, "memoryBytes": 0.0}
			namespaceMap[name] = entry
		}
		entry["cpuCores"] = series.Value
	}
	for _, series := range results["namespaceMemory"].Series {
		name := strings.TrimSpace(series.Labels["namespace"])
		if name == "" {
			continue
		}
		entry := namespaceMap[name]
		if entry == nil {
			entry = map[string]any{"name": name, "cpuCores": 0.0, "memoryBytes": 0.0}
			namespaceMap[name] = entry
		}
		entry["memoryBytes"] = series.Value
	}
	namespaceRows := make([]map[string]any, 0, len(namespaceMap))
	for _, row := range namespaceMap {
		namespaceRows = append(namespaceRows, row)
	}
	sort.Slice(namespaceRows, func(i, j int) bool {
		left, _ := namespaceRows[i]["cpuCores"].(float64)
		right, _ := namespaceRows[j]["cpuCores"].(float64)
		if left == right {
			leftMem, _ := namespaceRows[i]["memoryBytes"].(float64)
			rightMem, _ := namespaceRows[j]["memoryBytes"].(float64)
			return leftMem > rightMem
		}
		return left > right
	})
	if len(namespaceRows) > 5 {
		namespaceRows = namespaceRows[:5]
	}
	workloadMap := map[string]map[string]any{}
	for _, series := range results["workloadCPU"].Series {
		key := series.Labels["namespace"] + "/" + series.Labels["pod"]
		if series.Labels["pod"] == "" {
			continue
		}
		entry := workloadMap[key]
		if entry == nil {
			entry = map[string]any{
				"namespace": series.Labels["namespace"], "pod": series.Labels["pod"],
				"cpuCores": 0.0, "memoryBytes": 0.0,
			}
			workloadMap[key] = entry
		}
		entry["cpuCores"] = series.Value
	}
	for _, series := range results["workloadMemory"].Series {
		key := series.Labels["namespace"] + "/" + series.Labels["pod"]
		if series.Labels["pod"] == "" {
			continue
		}
		entry := workloadMap[key]
		if entry == nil {
			entry = map[string]any{
				"namespace": series.Labels["namespace"], "pod": series.Labels["pod"],
				"cpuCores": 0.0, "memoryBytes": 0.0,
			}
			workloadMap[key] = entry
		}
		entry["memoryBytes"] = series.Value
	}
	workloadRows := make([]map[string]any, 0, len(workloadMap))
	for _, row := range workloadMap {
		workloadRows = append(workloadRows, row)
	}
	sort.Slice(workloadRows, func(i, j int) bool {
		left, _ := workloadRows[i]["cpuCores"].(float64)
		right, _ := workloadRows[j]["cpuCores"].(float64)
		return left > right
	})
	if len(workloadRows) > 20 {
		workloadRows = workloadRows[:20]
	}
	return namespaceRows, workloadRows
}

// promQLKPIValue 返回 KPI 用的数值：没有数据时返回 nil（JSON 为 null），与真实的 0 区分。
func promQLKPIValue(result promQLResult) any {
	if result.Scalar != nil {
		return *result.Scalar
	}
	if len(result.Series) == 0 {
		return nil
	}
	if len(result.Series) == 1 {
		return result.Series[0].Value
	}
	return maxSeries(result.Series)
}

func percentOf(usage, request any) any {
	usageValue, usageOK := usage.(float64)
	requestValue, requestOK := request.(float64)
	if !usageOK || !requestOK || requestValue <= 0 {
		return nil
	}
	return usageValue / requestValue * 100
}

func firstRangeValues(result promQLResult) []float64 {
	if len(result.RangeSeries) == 0 {
		return []float64{}
	}
	values := result.RangeSeries[0].Values
	out := make([]float64, 0, len(values))
	for _, pair := range values {
		switch typed := pair[1].(type) {
		case float64:
			out = append(out, typed)
		case string:
			if parsed, err := strconv.ParseFloat(typed, 64); err == nil {
				out = append(out, parsed)
			}
		}
	}
	return out
}
