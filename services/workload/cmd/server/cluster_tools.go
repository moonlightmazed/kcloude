package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/cloudwego/hertz/pkg/protocol"
	"helm.sh/helm/v3/pkg/release"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

const (
	clusterToolPublicPrefix     = "/v1/tool-proxy"
	clusterToolTicketTTL        = time.Minute
	clusterToolSessionTTL       = 12 * time.Hour
	clusterToolChartBaseDefault = "https://charts.rancher.io/assets"
	clusterToolRepoName         = "rancher-charts"
	clusterToolNamespaceLabel   = "field.cattle.io/projectId"
	clusterToolSystemNamespace  = "system"
	clusterToolManagedLabel     = "kcloude.io/managed"
	clusterToolLoggingOutput    = "kcloude-kafka"
	clusterToolLoggingFlow      = "kcloude-all-logs"
)

var (
	gvrClusterToolLoggingOutputs = schema.GroupVersionResource{Group: "logging.banzaicloud.io", Version: "v1beta1", Resource: "clusteroutputs"}
	gvrClusterToolLoggingFlows   = schema.GroupVersionResource{Group: "logging.banzaicloud.io", Version: "v1beta1", Resource: "clusterflows"}
)

type clusterToolField struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Default     any      `json:"default,omitempty"`
	Options     []string `json:"options,omitempty"`
}

type clusterToolLaunch struct {
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	Scheme    string `json:"scheme"`
	Port      int    `json:"port"`
	Path      string `json:"path"`
}

type clusterToolSpec struct {
	ID               string
	Name             string
	ReleaseName      string
	ChartName        string
	CRDChartName     string
	Namespace        string
	DefaultVersion   string
	Description      string
	Feature          string
	Acceptance       string
	WorkloadSelector string
	CRDs             map[string][]string
	Fields           []clusterToolField
	Launch           *clusterToolLaunch
}

var clusterToolCatalog = []clusterToolSpec{
	{
		ID: "monitoring", Name: "Monitoring", ReleaseName: "rancher-monitoring", ChartName: "rancher-monitoring",
		CRDChartName: "rancher-monitoring-crd", Namespace: "cattle-monitoring-system",
		DefaultVersion: "106.0.0+up66.7.1-rancher.2",
		Description:    "Prometheus、Grafana、Alertmanager 与告警规则栈（rancher-monitoring）",
		Acceptance:     "OrbStack 已验证",
		CRDs: map[string][]string{
			"monitoring.coreos.com/v1":       {"prometheuses", "alertmanagers", "prometheusrules", "servicemonitors", "podmonitors"},
			"monitoring.coreos.com/v1alpha1": {"alertmanagerconfigs"},
		},
		Fields: []clusterToolField{
			{Key: "grafana.enabled", Label: "启用 Grafana", Type: "boolean", Default: true},
			{Key: "prometheus.prometheusSpec.retention", Label: "Prometheus 数据保留", Type: "string", Default: "2d", Description: "例如 2d、12h"},
			{Key: "alertmanager.config", Label: "默认通知配置", Type: "textarea", Description: "Alertmanager 根路由与接收器 YAML"},
		},
	},
	{
		ID: "logging", Name: "Logging", ReleaseName: "rancher-logging", ChartName: "rancher-logging",
		CRDChartName: "rancher-logging-crd", Namespace: "cattle-logging-system",
		DefaultVersion: "106.0.0+up4.10.0-rancher.1",
		Description:    "Fluent Bit + Fluentd Logging Operator 与日志流水线",
		Acceptance:     "OrbStack 已验证",
		CRDs: map[string][]string{
			"logging.banzaicloud.io/v1beta1": {"loggings", "flows", "clusterflows", "outputs", "clusteroutputs"},
		},
		Fields: []clusterToolField{
			{Key: "disablePvc", Label: "禁用持久卷", Type: "boolean", Default: true},
		},
	},
	{
		ID: "alerting-drivers", Name: "Alerting Drivers", ReleaseName: "rancher-alerting-drivers", ChartName: "rancher-alerting-drivers",
		Namespace:        "cattle-monitoring-system",
		DefaultVersion:   "106.0.0",
		Description:      "Alertmanager 第三方通知驱动（MS Teams prom2teams、阿里云短信 sachet）",
		Acceptance:       "OrbStack 已验证",
		WorkloadSelector: "app.kubernetes.io/name in (prom2teams,sachet)",
		Fields: []clusterToolField{
			{Key: "prom2teams.enabled", Label: "启用 prom2teams（MS Teams）", Type: "boolean", Default: true},
			{Key: "sachet.enabled", Label: "启用 sachet（阿里云短信）", Type: "boolean", Default: true},
		},
	},
	{
		ID: "istio", Name: "Istio", ReleaseName: "rancher-istio", ChartName: "rancher-istio",
		Namespace:      "istio-system",
		DefaultVersion: "106.0.0+up1.22.1",
		Description:    "Istio Service Mesh（istiod、ingress gateway、Kiali）与 VirtualService/DestinationRule 页面",
		Feature:        "istio-virtual-service-ui",
		Acceptance:     "OrbStack 已验证",
		Fields: []clusterToolField{
			{Key: "ingressGateways.enabled", Label: "启用 Ingress Gateway", Type: "boolean", Default: true},
			{Key: "ingressGateways.type", Label: "Ingress Gateway 类型", Type: "select", Default: "NodePort", Options: []string{"ClusterIP", "NodePort", "LoadBalancer"}},
			{Key: "kiali.enabled", Label: "启用 Kiali", Type: "boolean", Default: true},
			{Key: "cni.enabled", Label: "启用 Istio CNI", Type: "boolean", Default: false},
			{Key: "dns.enabled", Label: "启用 Istio DNS", Type: "boolean", Default: false},
			{Key: "tracing.enabled", Label: "启用 Tracing", Type: "boolean", Default: false},
		},
	},
	{
		ID: "gatekeeper", Name: "OPA Gatekeeper", ReleaseName: "rancher-gatekeeper", ChartName: "rancher-gatekeeper",
		CRDChartName: "rancher-gatekeeper-crd", Namespace: "gatekeeper-system",
		DefaultVersion: "104.0.1+up3.13.0",
		Description:    "OPA Gatekeeper 策略引擎与 ConstraintTemplate/Constraint 页面",
		Acceptance:     "OrbStack 已验证",
		CRDs: map[string][]string{
			"templates.gatekeeper.sh/v1beta1": {"constrainttemplates"},
		},
		Fields: []clusterToolField{
			{Key: "replicas", Label: "Gatekeeper 副本数", Type: "number", Default: 3},
			{Key: "auditInterval", Label: "审计间隔（秒）", Type: "number", Default: 60},
			{Key: "constraintViolationsLimit", Label: "单约束违规上限", Type: "number", Default: 20},
			{Key: "enableExternalData", Label: "启用外部数据", Type: "boolean", Default: true},
		},
	},
	{
		ID: "neuvector", Name: "NeuVector", ReleaseName: "neuvector", ChartName: "neuvector",
		Namespace:      "cattle-neuvector-system",
		DefaultVersion: "106.0.0+up2.8.5",
		Description:    "NeuVector 容器安全（controller、enforcer、manager、scanner）",
		Acceptance:     "OrbStack 已验证",
		Launch:         &clusterToolLaunch{Namespace: "cattle-neuvector-system", Service: "neuvector-service-webui", Scheme: "https", Port: 8443, Path: "/"},
		Fields: []clusterToolField{
			{Key: "controller.replicas", Label: "Controller 副本数", Type: "number", Default: 3},
			{Key: "enforcer.enabled", Label: "启用 Enforcer", Type: "boolean", Default: true},
			{Key: "manager.enabled", Label: "启用 Manager UI", Type: "boolean", Default: true},
		},
	},
	{
		ID: "longhorn", Name: "Longhorn", ReleaseName: "longhorn", ChartName: "longhorn",
		CRDChartName: "longhorn-crd", Namespace: "longhorn-system",
		DefaultVersion: "106.0.0+up1.6.4",
		Description:    "Longhorn 云原生分布式存储（manager、engine、UI）",
		Acceptance:     "OrbStack 部分验收（单节点限制）",
		Launch:         &clusterToolLaunch{Namespace: "longhorn-system", Service: "longhorn-frontend", Scheme: "http", Port: 80, Path: "/"},
		Fields: []clusterToolField{
			{Key: "service.ui.type", Label: "UI Service 类型", Type: "select", Default: "ClusterIP", Options: []string{"ClusterIP", "NodePort", "LoadBalancer"}},
			{Key: "longhornUI.replicas", Label: "UI 副本数", Type: "number", Default: 2},
			{Key: "defaultSettings.defaultReplicaCount", Label: "默认副本数", Type: "number", Default: 3},
		},
	},
}

var systemUpgradeControllerTool = clusterToolSpec{
	ID: "system-upgrade-controller", Name: "System Upgrade Controller",
	ReleaseName: "system-upgrade-controller", ChartName: "system-upgrade-controller",
	Namespace: "cattle-system", DefaultVersion: "106.0.0",
	Description: "Rancher 受控 Kubernetes 升级 Plan 执行器",
}

func clusterToolByID(id string) (clusterToolSpec, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, tool := range clusterToolCatalog {
		if tool.ID == id {
			return tool, true
		}
	}
	return clusterToolSpec{}, false
}

func clusterToolChartBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(config.Get("CLUSTER_TOOL_CHART_BASE_URL", "")), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(config.Get("OBSERVABILITY_CHART_BASE_URL", "")), "/")
	}
	if base == "" {
		base = clusterToolChartBaseDefault
	}
	return base
}

func clusterToolChartSpecs(tool clusterToolSpec, version string) []chartSpec {
	if version == "" {
		version = tool.DefaultVersion
	}
	names := []string{}
	if tool.CRDChartName != "" {
		names = append(names, tool.CRDChartName)
	}
	names = append(names, tool.ChartName)
	base := clusterToolChartBaseURL()
	specs := make([]chartSpec, 0, len(names))
	for _, name := range names {
		specs = append(specs, chartSpec{
			Name:      name,
			Version:   version,
			Namespace: tool.Namespace,
			URL:       fmt.Sprintf("%s/%s/%s-%s.tgz", base, name, name, version),
		})
	}
	return specs
}

func clusterToolValues(tool clusterToolSpec, cluster string, overrides map[string]any) (map[string]any, error) {
	var values map[string]any
	switch tool.ID {
	case "monitoring":
		values = monitoringChartValues()
		applyGrafanaEntrance(values, cluster)
	case "logging":
		values = loggingChartValues()
	case "alerting-drivers":
		values = map[string]any{
			"prom2teams": map[string]any{"enabled": true},
			"sachet":     map[string]any{"enabled": true},
		}
		applyKubectlHookImageOverride(values)
	default:
		values = map[string]any{}
	}
	if err := sanitizeClusterToolOverrides(tool, overrides); err != nil {
		return nil, err
	}
	applied := map[string]any{}
	for key, value := range overrides {
		if !setClusterToolValuePath(values, key, value) {
			return nil, fmt.Errorf("配置项 %s 无法写入 chart %s 的 values", key, tool.ChartName)
		}
		applied[key] = value
	}
	if len(applied) > 0 {
		values["kcloude"] = map[string]any{"overrides": applied}
	}
	return values, nil
}

func clusterToolFieldAllowed(tool clusterToolSpec, key string) bool {
	for _, field := range tool.Fields {
		if field.Key == key {
			return true
		}
	}
	return false
}

func sanitizeClusterToolOverrides(tool clusterToolSpec, overrides map[string]any) error {
	for key, value := range overrides {
		key = strings.TrimSpace(key)
		if key == "" {
			return fmt.Errorf("values 的键不能为空")
		}
		if !clusterToolFieldAllowed(tool, key) {
			return fmt.Errorf("chart %s 不支持配置项 %s", tool.ChartName, key)
		}
		if value == nil {
			return fmt.Errorf("配置项 %s 不能为空", key)
		}
		if text, ok := value.(string); ok && strings.TrimSpace(text) == "" {
			return fmt.Errorf("配置项 %s 不能为空", key)
		}
	}
	return nil
}

func clusterToolOverridesFromRelease(rel *release.Release) map[string]any {
	overrides := map[string]any{}
	if rel == nil || rel.Config == nil {
		return overrides
	}
	marker, _ := rel.Config["kcloude"].(map[string]any)
	if marker == nil {
		return overrides
	}
	stored, _ := marker["overrides"].(map[string]any)
	for key, value := range stored {
		overrides[key] = value
	}
	return overrides
}

func setClusterToolValuePath(values map[string]any, path string, value any) bool {
	parts := strings.Split(strings.TrimSpace(path), ".")
	if len(parts) == 0 || len(parts) > 6 {
		return false
	}
	current := values
	for _, part := range parts[:len(parts)-1] {
		if part == "" {
			return false
		}
		next, _ := current[part].(map[string]any)
		if next == nil {
			next = map[string]any{}
			current[part] = next
		}
		current = next
	}
	last := parts[len(parts)-1]
	if last == "" {
		return false
	}
	current[last] = value
	return true
}

func applyGrafanaEntrance(values map[string]any, cluster string) {
	segment := clusterToolPathSegment(cluster)
	if segment == "" {
		return
	}
	grafana, _ := values["grafana"].(map[string]any)
	if grafana == nil {
		grafana = map[string]any{}
		values["grafana"] = grafana
	}
	ini, _ := grafana["grafana.ini"].(map[string]any)
	if ini == nil {
		ini = map[string]any{}
		grafana["grafana.ini"] = ini
	}
	server, _ := ini["server"].(map[string]any)
	if server == nil {
		server = map[string]any{}
		ini["server"] = server
	}
	server["root_url"] = "%(protocol)s://%(domain)s:" + clusterToolPublicPrefix + "/" + segment + "/"
	server["serve_from_sub_url"] = true
}

func clusterToolPathSegment(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 63 || value == "." || value == ".." {
		return ""
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return ""
		}
	}
	return value
}

func clusterToolRequestContext(ctx context.Context, c *app.RequestContext) context.Context {
	return middleware.WithIdentityGroups(
		ctx,
		string(c.GetHeader(middleware.HeaderAuthUser)),
		middleware.RolesFromRequest(c),
		middleware.GroupsFromRequest(c),
	)
}

func clusterToolSystemFeatureEnabled(ctx context.Context, name string) bool {
	if strings.TrimSpace(name) == "" {
		return true
	}
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/internal/features?name="+url.QueryEscape(name), nil)
	if err != nil {
		return false
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return false
	}
	var parsed struct {
		Data struct {
			Value bool `json:"value"`
		} `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&parsed) != nil {
		return false
	}
	return parsed.Data.Value
}

func registerClusterToolRoutes(h *server.Hertz) {
	h.GET("/api/workload/cluster-tools", clusterToolListHandler)
	h.GET("/api/workload/cluster-tools/:id/values-schema", clusterToolValuesSchemaHandler)
	h.POST("/api/workload/cluster-tools/install", clusterToolActionHandler("install"))
	h.POST("/api/workload/cluster-tools/upgrade", clusterToolActionHandler("upgrade"))
	h.POST("/api/workload/cluster-tools/:id/configure", clusterToolActionHandler("configure"))
	h.POST("/api/workload/cluster-tools/uninstall", clusterToolActionHandler("uninstall"))
	h.POST("/api/workload/cluster-tools/remove-crds", clusterToolActionHandler("remove-crds"))
	h.POST("/api/workload/cluster-tools/:id/launch", clusterToolLaunchHandler)
	h.POST("/internal/workload/cluster-tools/system-upgrade-controller/install", systemUpgradeControllerInstallHandler)
	h.Any("/v1/tool-proxy/:cluster/:tool", clusterToolProxyEntryHandler)
	h.Any("/v1/tool-proxy/:cluster/:tool/*path", clusterToolProxyEntryHandler)
}

func systemUpgradeControllerInstallHandler(ctx context.Context, c *app.RequestContext) {
	body, err := clusterToolDecodeBody(c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	cluster := mapString(body, "cluster", "")
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	tool := systemUpgradeControllerTool
	installed, releaseStatus, err := clusterToolReleaseState(ctx, cluster, tool)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	if installed {
		response.OK(c, map[string]any{"cluster": cluster, "installed": true, "releaseStatus": releaseStatus, "version": tool.DefaultVersion})
		return
	}
	version := mapString(body, "version", tool.DefaultVersion)
	if !clusterToolVersionValid(version) {
		response.Fail(c, http.StatusBadRequest, "version 格式无效")
		return
	}
	if err := installClusterTool(ctx, cluster, tool, version, map[string]any{}); err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	response.OK(c, map[string]any{"cluster": cluster, "installed": true, "releaseStatus": "deployed", "version": version})
}

func clusterToolDecodeBody(c *app.RequestContext) (map[string]any, error) {
	raw, err := c.Body()
	if err != nil {
		return nil, fmt.Errorf("读取请求体失败")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	body := map[string]any{}
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, fmt.Errorf("请求体必须是 JSON 对象")
	}
	return body, nil
}

func clusterToolBodyOverrides(body map[string]any) (map[string]any, error) {
	raw, exists := body["values"]
	if !exists || raw == nil {
		return map[string]any{}, nil
	}
	switch value := raw.(type) {
	case string:
		if strings.TrimSpace(value) == "" {
			return map[string]any{}, nil
		}
		parsed, _, err := helmValuesFromBody(body)
		if err != nil {
			return nil, err
		}
		return parsed, nil
	case map[string]any:
		return value, nil
	default:
		return nil, fmt.Errorf("values 必须是 YAML 字符串或 JSON 对象")
	}
}

func clusterToolListHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	requestCtx := clusterToolRequestContext(ctx, c)
	if _, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster); err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	rows := make([]map[string]any, 0, len(clusterToolCatalog))
	for _, tool := range clusterToolCatalog {
		status, err := queryClusterToolStatus(requestCtx, tool, cluster)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		rows = append(rows, status)
	}
	response.OK(c, rows)
}

func clusterToolValuesSchemaHandler(ctx context.Context, c *app.RequestContext) {
	tool, ok := clusterToolByID(string(c.Param("id")))
	if !ok {
		response.Fail(c, http.StatusNotFound, "集群工具不存在")
		return
	}
	version := strings.TrimSpace(string(c.Query("version")))
	if version == "" {
		version = tool.DefaultVersion
	}
	if !clusterToolVersionValid(version) {
		response.Fail(c, http.StatusBadRequest, "version 格式无效")
		return
	}
	response.OK(c, map[string]any{
		"id":             tool.ID,
		"name":           tool.Name,
		"version":        version,
		"defaultVersion": tool.DefaultVersion,
		"namespace":      tool.Namespace,
		"chartName":      tool.ChartName,
		"repoName":       clusterToolRepoName,
		"acceptance":     tool.Acceptance,
		"fields":         tool.Fields,
	})
}

func clusterToolVersionValid(version string) bool {
	if version == "" || len(version) > 80 {
		return false
	}
	for _, r := range version {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '.' || r == '+' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func clusterToolActionHandler(action string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body, err := clusterToolDecodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		cluster := mapString(body, "cluster", "")
		if cluster == "" {
			cluster = strings.TrimSpace(string(c.Query("cluster")))
		}
		toolID := mapString(body, "tool", mapString(body, "id", mapString(body, "component", "")))
		if action == "configure" {
			if toolID == "" {
				toolID = string(c.Param("id"))
			}
		}
		tool, ok := clusterToolByID(toolID)
		if !ok {
			response.Fail(c, http.StatusBadRequest, "tool 参数无效")
			return
		}
		if cluster == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 cluster 或 tool")
			return
		}
		version := strings.TrimSpace(mapString(body, "version", ""))
		if version == "" {
			version = tool.DefaultVersion
		}
		if !clusterToolVersionValid(version) {
			response.Fail(c, http.StatusBadRequest, "version 格式无效")
			return
		}
		overrides, err := clusterToolBodyOverrides(body)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		if err := sanitizeClusterToolOverrides(tool, overrides); err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		requestCtx := clusterToolRequestContext(ctx, c)
		if _, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster); err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		installed, releaseStatus, err := clusterToolReleaseState(requestCtx, cluster, tool)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		switch action {
		case "install":
			if installed {
				response.Fail(c, http.StatusConflict, fmt.Sprintf("%s 已安装（%s），请使用升级", tool.ID, releaseStatus))
				return
			}
		case "upgrade", "configure":
			if !installed {
				response.Fail(c, http.StatusPreconditionFailed, fmt.Sprintf("%s 未安装，请先安装", tool.ID))
				return
			}
		case "uninstall":
			if !installed {
				response.Fail(c, http.StatusPreconditionFailed, fmt.Sprintf("%s 未安装", tool.ID))
				return
			}
		case "remove-crds":
			if tool.CRDChartName == "" {
				response.Fail(c, http.StatusBadRequest, fmt.Sprintf("%s 没有独立的 CRD chart，无需删除 CRD", tool.ID))
				return
			}
			if installed {
				response.Fail(c, http.StatusConflict, fmt.Sprintf("%s 主组件仍处于安装状态（%s），请先卸载主组件再删除 CRD", tool.ID, releaseStatus))
				return
			}
			crdInstalled, _, crdErr := clusterToolCRDReleaseState(requestCtx, cluster, tool)
			if crdErr != nil {
				response.Fail(c, http.StatusBadGateway, crdErr.Error())
				return
			}
			if !crdInstalled {
				response.Fail(c, http.StatusPreconditionFailed, fmt.Sprintf("%s 的 CRD chart 未安装", tool.ID))
				return
			}
		}
		active, err := hasActiveHelmOperation(requestCtx, cluster, tool.Namespace, tool.ReleaseName)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		if active {
			response.Fail(c, http.StatusConflict, fmt.Sprintf("%s 的 %s 任务正在进行中", cluster, tool.ID))
			return
		}
		op, err := insertClusterToolOperation(requestCtx, action, tool, cluster, version, overrides)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		response.OK(c, map[string]any{"status": "Pending", "operation": op})
	}
}

func clusterToolReleaseState(ctx context.Context, cluster string, tool clusterToolSpec) (bool, string, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return false, "", err
	}
	platform := clusterToolPlatformClients(clients)
	_, status, err := helmReleaseVersion(ctx, platform.Kube, tool.Namespace, tool.ReleaseName)
	if err != nil {
		if apierrors.IsNotFound(err) || strings.Contains(strings.ToLower(err.Error()), "not found") {
			return false, "", nil
		}
		return false, "", err
	}
	return true, status, nil
}

func clusterToolCRDReleaseState(ctx context.Context, cluster string, tool clusterToolSpec) (bool, string, error) {
	if tool.CRDChartName == "" {
		return false, "", nil
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return false, "", err
	}
	platform := clusterToolPlatformClients(clients)
	_, status, err := helmReleaseVersion(ctx, platform.Kube, tool.Namespace, tool.CRDChartName)
	if err != nil {
		if apierrors.IsNotFound(err) || strings.Contains(strings.ToLower(err.Error()), "not found") {
			return false, "", nil
		}
		return false, "", err
	}
	return true, status, nil
}

func clusterToolPlatformClients(clients *kubeclient.Clients) *kubeclient.Clients {
	if platform, err := clients.AsPlatform(); err == nil && platform != nil {
		return platform
	}
	return clients
}

func queryClusterToolStatus(ctx context.Context, tool clusterToolSpec, cluster string) (map[string]any, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	status := map[string]any{
		"id": tool.ID, "name": tool.Name, "tool": tool.ID,
		"namespace": tool.Namespace, "chartName": tool.ChartName, "crdChartName": tool.CRDChartName, "repoName": clusterToolRepoName,
		"description": tool.Description, "acceptance": tool.Acceptance,
		"defaultVersion": tool.DefaultVersion, "version": "", "installed": false, "ready": false,
		"enabled": true, "status": "not-installed", "releaseStatus": "", "crdsInstalled": false,
		"crds":        map[string]any{"present": map[string]bool{}, "missing": []string{}},
		"deployments": []map[string]any{}, "workloads": []map[string]any{},
		"userOverrides": map[string]any{}, "error": "",
		"launchable": tool.Launch != nil,
	}
	if tool.Feature != "" {
		status["feature"] = tool.Feature
		status["enabled"] = clusterToolSystemFeatureEnabled(ctx, tool.Feature)
	}
	present := map[string]bool{}
	missing := make([]string, 0)
	var discoveryErr error
	for groupVersion, resources := range tool.CRDs {
		list, err := clients.Kube.Discovery().ServerResourcesForGroupVersion(groupVersion)
		if err != nil && !apierrors.IsNotFound(err) {
			discoveryErr = err
		}
		found := map[string]bool{}
		if list != nil {
			for _, resource := range list.APIResources {
				found[resource.Name] = true
			}
		}
		for _, resource := range resources {
			key := groupVersion + "/" + resource
			if found[resource] {
				present[key] = true
			} else {
				present[key] = false
				missing = append(missing, key)
			}
		}
	}
	sort.Strings(missing)
	platform := clusterToolPlatformClients(clients)
	version, releaseStatus, versionErr := helmReleaseVersion(ctx, platform.Kube, tool.Namespace, tool.ReleaseName)
	installed := versionErr == nil
	crdsInstalled := len(tool.CRDs) == 0 || len(missing) == 0 && len(present) > 0
	status["installed"] = installed
	status["crdsInstalled"] = crdsInstalled
	status["releaseStatus"] = releaseStatus
	status["crds"] = map[string]any{"present": present, "missing": missing}
	deploymentRows, deploymentErr := clusterToolDeployments(ctx, clients.Kube, tool.Namespace, tool.WorkloadSelector)
	workloadRows, workloadErr := clusterToolWorkloads(ctx, clients.Kube, tool.Namespace, tool.WorkloadSelector, deploymentRows)
	status["deployments"] = deploymentRows
	status["workloads"] = workloadRows
	allReady := installed && len(workloadRows) > 0
	for _, row := range workloadRows {
		if ready, _ := row["ready"].(bool); !ready {
			allReady = false
			break
		}
	}
	status["ready"] = allReady
	var statusErr error
	if discoveryErr != nil {
		statusErr = discoveryErr
	} else if deploymentErr != nil {
		statusErr = deploymentErr
	} else if workloadErr != nil {
		statusErr = workloadErr
	}
	if statusErr != nil {
		status["error"] = statusErr.Error()
	}
	if versionErr == nil {
		status["version"] = version
		status["userOverrides"] = clusterToolUserOverrides(ctx, platform.Kube, tool.Namespace, tool.ReleaseName)
	} else if !apierrors.IsNotFound(versionErr) && status["error"] == "" {
		status["error"] = versionErr.Error()
	}
	if tool.ID == "logging" {
		status["ingestConfigured"] = clusterToolLoggingPipelineConfigured(ctx, clients)
	}
	if tool.ID == "alerting-drivers" {
		status["webhookPresets"] = map[string]any{
			"msTeams":    "http://rancher-alerting-drivers-prom2teams.cattle-monitoring-system.svc:8089/v2/connector",
			"alibabaSMS": "http://rancher-alerting-drivers-sachet.cattle-monitoring-system.svc:9876/alert",
		}
	}
	if op, ok := latestClusterToolOperation(cluster, tool.ID); ok {
		status["job"] = op
	}
	jobStatus := ""
	if job, ok := status["job"].(map[string]any); ok {
		jobStatus = mapString(job, "status", "")
		if jobStatus == "Pending" || jobStatus == "Running" {
			jobAction := mapString(job, "action", "")
			switch {
			case strings.HasSuffix(jobAction, "-install"):
				status["status"] = "installing"
			case strings.HasSuffix(jobAction, "-upgrade"):
				status["status"] = "upgrading"
			case strings.HasSuffix(jobAction, "-configure"):
				status["status"] = "configuring"
			case strings.HasSuffix(jobAction, "-uninstall"):
				status["status"] = "uninstalling"
			case strings.HasSuffix(jobAction, "-remove-crds"):
				status["status"] = "removing-crds"
			default:
				status["status"] = "pending"
			}
			return status, nil
		}
		if jobStatus == "Failed" {
			if !installed || strings.EqualFold(releaseStatus, "failed") {
				status["status"] = "failed"
				return status, nil
			}
			if !allReady {
				status["status"] = "degraded"
				return status, nil
			}
		}
	}
	if installed {
		if strings.EqualFold(releaseStatus, "failed") {
			status["status"] = "failed"
		} else if allReady {
			status["status"] = "ready"
		} else if len(workloadRows) == 0 {
			status["status"] = "pending"
		} else {
			status["status"] = "degraded"
		}
	} else {
		status["status"] = "not-installed"
	}
	return status, nil
}

func clusterToolDeployments(ctx context.Context, client kubernetes.Interface, namespace, selector string) ([]map[string]any, error) {
	list, err := client.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return []map[string]any{}, nil
		}
		return []map[string]any{}, err
	}
	rows := make([]map[string]any, 0, len(list.Items))
	for _, deployment := range list.Items {
		desired := int32(1)
		if deployment.Spec.Replicas != nil {
			desired = *deployment.Spec.Replicas
		}
		ready := desired == 0 || deployment.Status.ReadyReplicas >= desired
		rows = append(rows, map[string]any{
			"kind": "Deployment", "name": deployment.Name, "desired": desired,
			"readyReplicas": deployment.Status.ReadyReplicas, "ready": ready,
		})
	}
	return rows, nil
}

func clusterToolWorkloads(ctx context.Context, client kubernetes.Interface, namespace, selector string, deploymentRows []map[string]any) ([]map[string]any, error) {
	rows := append([]map[string]any{}, deploymentRows...)
	options := metav1.ListOptions{LabelSelector: selector}
	statefulSets, err := client.AppsV1().StatefulSets(namespace).List(ctx, options)
	if err != nil && !apierrors.IsNotFound(err) {
		return rows, err
	}
	if statefulSets != nil {
		for _, item := range statefulSets.Items {
			desired := int32(1)
			if item.Spec.Replicas != nil {
				desired = *item.Spec.Replicas
			}
			rows = append(rows, map[string]any{
				"kind": "StatefulSet", "name": item.Name, "desired": desired,
				"readyReplicas": item.Status.ReadyReplicas, "ready": desired == 0 || item.Status.ReadyReplicas >= desired,
			})
		}
	}
	daemonSets, err := client.AppsV1().DaemonSets(namespace).List(ctx, options)
	if err != nil && !apierrors.IsNotFound(err) {
		return rows, err
	}
	if daemonSets != nil {
		for _, item := range daemonSets.Items {
			desired := item.Status.DesiredNumberScheduled
			rows = append(rows, map[string]any{
				"kind": "DaemonSet", "name": item.Name, "desired": desired,
				"readyReplicas": item.Status.NumberReady, "ready": desired == 0 || item.Status.NumberReady >= desired,
			})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return fmt.Sprint(rows[i]["name"]) < fmt.Sprint(rows[j]["name"])
	})
	return rows, nil
}

func clusterToolUserOverrides(ctx context.Context, client kubernetes.Interface, namespace, releaseName string) map[string]any {
	overrides := map[string]any{}
	secret, found, err := latestHelmReleaseSecret(ctx, client, namespace, releaseName)
	if err != nil || !found {
		return overrides
	}
	_, _, config, err := decodeHelmRelease(secret)
	if err != nil {
		return overrides
	}
	return clusterToolOverridesFromRelease(&release.Release{Config: config})
}

func latestClusterToolOperation(cluster, tool string) (map[string]any, bool) {
	if workloadDB == nil {
		return nil, false
	}
	var raw []byte
	err := workloadDB.QueryRow(
		"SELECT data FROM `workload_helm_operations` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.payload.tool')) = ? ORDER BY id DESC LIMIT 1",
		cluster, tool).Scan(&raw)
	if err != nil {
		return nil, false
	}
	op := map[string]any{}
	if json.Unmarshal(raw, &op) != nil {
		return nil, false
	}
	return helmOperationPublicView(op), true
}

func insertClusterToolOperation(ctx context.Context, action string, tool clusterToolSpec, cluster, version string, overrides map[string]any) (map[string]any, error) {
	if workloadDB == nil {
		return nil, fmt.Errorf("数据库不可用")
	}
	opAction := "cluster-tool-" + action
	op := newHelmOperationBase(ctx, opAction, tool.ReleaseName, tool.Namespace, cluster, tool.ChartName, version, clusterToolRepoName)
	op["payload"] = map[string]any{"tool": tool.ID, "cluster": cluster, "version": version, "values": overrides}
	raw, err := json.Marshal(op)
	if err != nil {
		return nil, err
	}
	result, err := workloadDB.ExecContext(ctx, "INSERT INTO `workload_helm_operations` (name, data) VALUES (?, ?)", mapString(op, "name", ""), raw)
	if err != nil {
		return nil, fmt.Errorf("创建集群工具操作失败: %w", err)
	}
	id, _ := result.LastInsertId()
	op["_id"] = uint64(id)
	bumpWorkloadCRUDCache("workload_helm_operations")
	if err := enqueueHelmOperationID(uint64(id)); err != nil {
		_ = mutateHelmOperation(uint64(id), func(current map[string]any) error {
			current["status"] = "Failed"
			current["error"] = err.Error()
			current["finishedAt"] = crud.Now()
			return nil
		})
		return nil, err
	}
	return helmOperationPublicView(op), nil
}

func executeClusterToolOperation(ctx context.Context, action string, payload map[string]any) (map[string]any, error) {
	toolID := mapString(payload, "tool", "")
	tool, ok := clusterToolByID(toolID)
	if !ok {
		return nil, fmt.Errorf("集群工具不存在: %s", toolID)
	}
	cluster := mapString(payload, "cluster", "")
	version := mapString(payload, "version", tool.DefaultVersion)
	overrides, _ := payload["values"].(map[string]any)
	if overrides == nil {
		overrides = map[string]any{}
	}
	switch action {
	case "cluster-tool-install", "cluster-tool-upgrade", "cluster-tool-configure":
		if err := installClusterTool(ctx, cluster, tool, version, overrides); err != nil {
			return nil, err
		}
		return map[string]any{"tool": tool.ID, "cluster": cluster, "version": version, "installed": true}, nil
	case "cluster-tool-uninstall":
		if err := uninstallClusterTool(ctx, cluster, tool); err != nil {
			return nil, err
		}
		return map[string]any{"tool": tool.ID, "cluster": cluster, "uninstalled": true}, nil
	case "cluster-tool-remove-crds":
		if err := removeClusterToolCRDs(ctx, cluster, tool); err != nil {
			return nil, err
		}
		return map[string]any{"tool": tool.ID, "cluster": cluster, "crdsRemoved": true}, nil
	default:
		return nil, fmt.Errorf("不支持的集群工具操作 %s", action)
	}
}

// ---- launch tickets and /v1/tool-proxy ----

type clusterToolSession struct {
	Actor       string   `json:"actor"`
	Groups      []string `json:"groups,omitempty"`
	Cluster     string   `json:"cluster"`
	Tool        string   `json:"tool"`
	ExpiresAt   int64    `json:"expiresAt"`
	Impersonate bool     `json:"impersonate"`
}

type clusterToolTicket struct {
	cluster   string
	tool      string
	session   clusterToolSession
	expiresAt time.Time
}

var (
	clusterToolTicketsMu sync.Mutex
	clusterToolTickets   = map[string]clusterToolTicket{}
)

func clusterToolCookieName(tool string) string {
	return "kcloude_tool_" + tool
}

func clusterToolLaunchHandler(ctx context.Context, c *app.RequestContext) {
	tool, ok := clusterToolByID(string(c.Param("id")))
	if !ok {
		response.Fail(c, http.StatusNotFound, "集群工具不存在")
		return
	}
	if tool.Launch == nil {
		response.Fail(c, http.StatusBadRequest, fmt.Sprintf("%s 没有可启动的 UI 入口", tool.ID))
		return
	}
	body, err := clusterToolDecodeBody(c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	cluster := mapString(body, "cluster", "")
	if cluster == "" {
		cluster = strings.TrimSpace(string(c.Query("cluster")))
	}
	if cluster == "" || clusterToolPathSegment(cluster) == "" {
		response.Fail(c, http.StatusBadRequest, "缺少有效的 cluster 参数")
		return
	}
	requestCtx := clusterToolRequestContext(ctx, c)
	installed, _, err := clusterToolReleaseState(requestCtx, cluster, tool)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	if !installed {
		response.Fail(c, http.StatusPreconditionFailed, fmt.Sprintf("%s 未安装，无法打开 UI", tool.Name))
		return
	}
	identity := middleware.IdentityFromContext(requestCtx)
	if identity == nil || strings.TrimSpace(identity.Actor) == "" {
		response.Fail(c, http.StatusUnauthorized, "无法识别当前用户")
		return
	}
	ticketID, err := newClusterToolTicket()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	session := clusterToolSession{
		Actor: identity.Actor, Groups: append([]string{}, identity.Groups...),
		Cluster: cluster, Tool: tool.ID, ExpiresAt: time.Now().Add(clusterToolSessionTTL).Unix(),
		Impersonate: !middleware.HasAdminRole(identity.Roles),
	}
	clusterToolTicketsMu.Lock()
	clusterToolTickets[ticketID] = clusterToolTicket{
		cluster: cluster, tool: tool.ID, session: session, expiresAt: time.Now().Add(clusterToolTicketTTL),
	}
	clusterToolTicketsMu.Unlock()
	response.OK(c, map[string]any{
		"path":      clusterToolPublicPrefix + "/" + cluster + "/" + tool.ID + "/",
		"ticket":    ticketID,
		"expiresIn": int(clusterToolTicketTTL.Seconds()),
	})
}

func newClusterToolTicket() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func consumeClusterToolTicket(cluster, tool, id string) (clusterToolSession, bool) {
	clusterToolTicketsMu.Lock()
	defer clusterToolTicketsMu.Unlock()
	ticket, ok := clusterToolTickets[id]
	if !ok {
		return clusterToolSession{}, false
	}
	delete(clusterToolTickets, id)
	if time.Now().After(ticket.expiresAt) || ticket.cluster != cluster || ticket.tool != tool {
		return clusterToolSession{}, false
	}
	return ticket.session, true
}

func clusterToolSignature(cookieName, encoded string) string {
	mac := hmac.New(sha256.New, []byte(config.JWTSecret()))
	mac.Write([]byte(cookieName + "." + encoded))
	return hex.EncodeToString(mac.Sum(nil))
}

func signClusterToolSession(tool string, session clusterToolSession) (string, error) {
	payload, err := json.Marshal(session)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + clusterToolSignature(clusterToolCookieName(tool), encoded), nil
}

func verifyClusterToolSession(tool, cookie, cluster string) (clusterToolSession, error) {
	encoded, signature, ok := strings.Cut(strings.TrimSpace(cookie), ".")
	if !ok {
		return clusterToolSession{}, fmt.Errorf("会话格式无效")
	}
	expected := clusterToolSignature(clusterToolCookieName(tool), encoded)
	if !hmac.Equal([]byte(signature), []byte(expected)) {
		return clusterToolSession{}, fmt.Errorf("会话签名无效")
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return clusterToolSession{}, fmt.Errorf("会话内容无效")
	}
	session := clusterToolSession{}
	if err := json.Unmarshal(payload, &session); err != nil {
		return clusterToolSession{}, fmt.Errorf("会话内容无效")
	}
	if session.Cluster != cluster || session.Tool != tool || strings.TrimSpace(session.Actor) == "" {
		return clusterToolSession{}, fmt.Errorf("会话与工具不匹配")
	}
	if session.ExpiresAt <= time.Now().Unix() {
		return clusterToolSession{}, fmt.Errorf("会话已过期")
	}
	return session, nil
}

func clusterToolProxyEntryHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Param("cluster")))
	toolID := strings.ToLower(strings.TrimSpace(string(c.Param("tool"))))
	tool, ok := clusterToolByID(toolID)
	if !ok || tool.Launch == nil || clusterToolPathSegment(cluster) == "" {
		response.Fail(c, http.StatusNotFound, "工具入口无效")
		return
	}
	prefix := clusterToolPublicPrefix + "/" + cluster + "/" + toolID
	if ticketID := strings.TrimSpace(string(c.Query("ticket"))); ticketID != "" {
		session, ok := consumeClusterToolTicket(cluster, toolID, ticketID)
		if !ok {
			response.Fail(c, http.StatusForbidden, "工具入口票据无效或已过期，请回到 Kcloude 页面重新打开")
			return
		}
		value, err := signClusterToolSession(toolID, session)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		secure := strings.EqualFold(strings.TrimSpace(string(c.GetHeader("X-Forwarded-Proto"))), "https")
		c.SetCookie(clusterToolCookieName(toolID), value, int(clusterToolSessionTTL.Seconds()), prefix+"/", "", protocol.CookieSameSiteLaxMode, secure, true)
		c.Redirect(http.StatusFound, []byte(prefix+"/"))
		return
	}
	cookie := strings.TrimSpace(string(c.Cookie(clusterToolCookieName(toolID))))
	if cookie == "" {
		response.Fail(c, http.StatusUnauthorized, "工具会话不存在或已过期，请回到 Kcloude 页面重新打开")
		return
	}
	session, err := verifyClusterToolSession(toolID, cookie, cluster)
	if err != nil {
		response.Fail(c, http.StatusUnauthorized, "工具会话无效或已过期，请回到 Kcloude 页面重新打开")
		return
	}
	target, err := url.Parse(strings.TrimRight(config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"), "/"))
	if err != nil || target.Host == "" {
		response.Fail(c, http.StatusServiceUnavailable, "集群服务地址无效")
		return
	}
	downstream := strings.TrimPrefix(string(c.Request.URI().Path()), prefix)
	if downstream == "" || !strings.HasPrefix(downstream, "/") {
		downstream = "/"
	}
	basePath := tool.Launch.Path
	if basePath == "" {
		basePath = "/"
	}
	servicePath := "/api/v1/namespaces/" + url.PathEscape(tool.Launch.Namespace) + "/services/" + tool.Launch.Scheme + ":" + tool.Launch.Service + ":" + fmt.Sprint(tool.Launch.Port) + "/proxy"
	combinedPath := strings.TrimRight(servicePath+strings.TrimRight(basePath, "/"), "/") + downstream
	if strings.HasSuffix(downstream, "/") && !strings.HasSuffix(combinedPath, "/") {
		combinedPath += "/"
	}
	forwardCookies := make([]string, 0, 4)
	for _, line := range strings.Split(string(c.GetHeader("Cookie")), ";") {
		line = strings.TrimSpace(line)
		if name, _, ok := strings.Cut(line, "="); ok && name != "" && name != clusterToolCookieName(toolID) {
			forwardCookies = append(forwardCookies, line)
		}
	}
	query, _ := url.ParseQuery(string(c.Request.URI().QueryString()))
	query.Del("ticket")
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1
	proxy.Director = nil
	proxy.ModifyResponse = func(resp *http.Response) error {
		location := strings.TrimSpace(resp.Header.Get("Location"))
		if location == "" {
			return nil
		}
		parsed, err := url.Parse(location)
		if err != nil {
			return nil
		}
		if strings.Contains(parsed.Path, "/api/v1/namespaces/") && strings.Contains(parsed.Path, "/proxy") {
			idx := strings.Index(parsed.Path, "/proxy")
			rest := parsed.Path[idx+len("/proxy"):]
			if rest == "" {
				rest = "/"
			}
			parsed.Scheme = ""
			parsed.Host = ""
			parsed.Path = prefix + rest
			resp.Header.Set("Location", parsed.String())
		} else if strings.HasPrefix(location, "/") && !strings.HasPrefix(location, prefix) {
			resp.Header.Set("Location", prefix+location)
		}
		return nil
	}
	proxy.Rewrite = func(pr *httputil.ProxyRequest) {
		pr.Out.URL.Scheme = target.Scheme
		pr.Out.URL.Host = target.Host
		pr.Out.URL.Path = "/internal/k8s-proxy/" + url.PathEscape(cluster) + combinedPath
		pr.Out.URL.RawPath = ""
		pr.Out.URL.RawQuery = query.Encode()
		pr.Out.Host = target.Host
		pr.Out.Header.Del("X-Internal-Token")
		pr.Out.Header.Del("X-Gateway-Auth")
		pr.Out.Header.Del("Authorization")
		pr.Out.Header.Del("Cookie")
		for _, line := range forwardCookies {
			pr.Out.Header.Add("Cookie", line)
		}
		pr.Out.Header.Set("X-Forwarded-Prefix", prefix)
		if session.Impersonate {
			pr.Out.Header.Set("Impersonate-User", session.Actor)
			pr.Out.Header.Set("Impersonate-Group", "system:authenticated")
			for _, group := range session.Groups {
				if group = strings.TrimSpace(group); group != "" {
					pr.Out.Header.Add("Impersonate-Group", group)
				}
			}
		}
		middleware.ApplyInternalHeaders(pr.Out.Header, config.InternalToken(), config.JWTSecret())
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, proxyErr error) {
		logger.Printf("[workload] 工具代理失败 cluster=%s tool=%s: %v", cluster, toolID, proxyErr)
		http.Error(w, "工具暂不可访问: "+proxyErr.Error(), http.StatusBadGateway)
	}
	adaptor.HertzHandler(proxy)(ctx, c)
}
