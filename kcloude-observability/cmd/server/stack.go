package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"

	"kcloude/kcloude-common/config"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

const (
	monitoringChartVersion = "106.0.0+up66.7.1-rancher.2"
	loggingChartVersion    = "106.0.0+up4.10.0-rancher.1"
	// rancher-alerting-drivers 提供 MS Teams、阿里云短信等第三方 webhook 驱动，按需安装。
	alertingDriversChartVersion = "106.0.0"
	// prom2teams 与 sachet 的 Service 名称由 chart 固定，Receiver 的 webhook 地址直接指向它们。
	alertingDriversMSTeamsURL    = "http://rancher-alerting-drivers-prom2teams." + monitoringNamespace + ".svc:8089/v2/connector"
	alertingDriversAlibabaSMSURL = "http://rancher-alerting-drivers-sachet." + monitoringNamespace + ".svc:9876/alert"

	monitoringChartBaseURL = "https://charts.rancher.io/assets"
	monitoringNamespace    = "cattle-monitoring-system"
	loggingNamespace       = "cattle-logging-system"

	monitoringUIAccessRoleName = "kcloude-monitoring-ui-access"
	loggingDefaultOutputName   = "kcloude-kafka"
	loggingDefaultFlowName     = "kcloude-all-logs"

	monitoringStackTimeout = 10 * time.Minute
)

var (
	gvrLoggingClusterOutputs = schema.GroupVersionResource{Group: "logging.banzaicloud.io", Version: "v1beta1", Resource: "clusteroutputs"}
	gvrLoggingClusterFlows   = schema.GroupVersionResource{Group: "logging.banzaicloud.io", Version: "v1beta1", Resource: "clusterflows"}

	stackJobMu sync.Mutex
	stackJobs  = map[string]stackJob{}

	// observabilityComponents 是可按需安装的全部组件。
	observabilityComponents = []string{"monitoring", "logging", "alerting-drivers"}
)

type chartSpec struct {
	Name      string
	Version   string
	URL       string
	Namespace string
}

type stackJob struct {
	Cluster    string `json:"cluster"`
	Component  string `json:"component"`
	Action     string `json:"action"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	Version    string `json:"version,omitempty"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt,omitempty"`
}

func mapString(values map[string]any, key, fallback string) string {
	value, ok := values[key]
	if !ok || value == nil {
		return fallback
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "" || text == "<nil>" {
		return fallback
	}
	return text
}

func observabilityChartBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(config.Get("OBSERVABILITY_CHART_BASE_URL", monitoringChartBaseURL)), "/")
	if base == "" {
		base = monitoringChartBaseURL
	}
	return base
}

func observabilityChartSpecs(component string) ([]chartSpec, error) {
	base := observabilityChartBaseURL()
	spec := func(name, version, namespace string) chartSpec {
		return chartSpec{
			Name:      name,
			Version:   version,
			Namespace: namespace,
			URL:       fmt.Sprintf("%s/%s/%s-%s.tgz", base, name, name, version),
		}
	}
	switch strings.ToLower(strings.TrimSpace(component)) {
	case "monitoring":
		return []chartSpec{
			spec("rancher-monitoring-crd", monitoringChartVersion, monitoringNamespace),
			spec("rancher-monitoring", monitoringChartVersion, monitoringNamespace),
		}, nil
	case "logging":
		return []chartSpec{
			spec("rancher-logging-crd", loggingChartVersion, loggingNamespace),
			spec("rancher-logging", loggingChartVersion, loggingNamespace),
		}, nil
	case "alerting-drivers":
		return []chartSpec{
			spec("rancher-alerting-drivers", alertingDriversChartVersion, monitoringNamespace),
		}, nil
	default:
		return nil, fmt.Errorf("不支持的可观测性组件 %q", component)
	}
}

func monitoringChartValues() map[string]any {
	values := map[string]any{
		// 与 Rancher 默认一致：prometheus-adapter 提供自定义指标 API（HPA 用）。
		// 资源指标 metrics.k8s.io（kubectl top、Pod 资源指标）由集群自身的 metrics-server 提供，
		// Rancher 的 Monitoring 不负责安装，这里同样不装；adapter 的 rules.resource 保持 chart 默认。
		"prometheus-adapter": map[string]any{
			"enabled": true,
			"prometheus": map[string]any{
				"url":  "http://rancher-monitoring-prometheus." + monitoringNamespace + ".svc",
				"port": 9090,
			},
		},
		"thanosRuler":           map[string]any{"enabled": false},
		"windowsMonitoring":     map[string]any{"enabled": false},
		"rancherMonitoring":     map[string]any{"enabled": false},
		"kubeControllerManager": map[string]any{"enabled": false},
		"kubeScheduler":         map[string]any{"enabled": false},
		"kubeProxy":             map[string]any{"enabled": false},
		"kubeEtcd":              map[string]any{"enabled": false},
		"prometheus": map[string]any{
			"prometheusSpec": map[string]any{
				"replicas":           1,
				"scrapeInterval":     "30s",
				"evaluationInterval": "15s",
				"retention":          "2d",
				"resources": map[string]any{
					"requests": map[string]any{"cpu": "100m", "memory": "256Mi"},
					"limits":   map[string]any{"cpu": "1000m", "memory": "1Gi"},
				},
			},
			"service": map[string]any{"type": "ClusterIP"},
		},
		"alertmanager": map[string]any{
			"alertmanagerSpec": map[string]any{
				"replicas": 1,
				"resources": map[string]any{
					"requests": map[string]any{"cpu": "50m", "memory": "64Mi"},
					"limits":   map[string]any{"cpu": "500m", "memory": "256Mi"},
				},
			},
			"service": map[string]any{"type": "ClusterIP"},
		},
		"grafana": map[string]any{
			"enabled": true,
			"resources": map[string]any{
				"requests": map[string]any{"cpu": "50m", "memory": "128Mi"},
				"limits":   map[string]any{"cpu": "300m", "memory": "300Mi"},
			},
			"service": map[string]any{"type": "ClusterIP"},
		},
		"prometheusOperator": map[string]any{
			"resources": map[string]any{
				"requests": map[string]any{"cpu": "50m", "memory": "64Mi"},
				"limits":   map[string]any{"cpu": "300m", "memory": "256Mi"},
			},
		},
		"kube-state-metrics": map[string]any{
			"resources": map[string]any{
				"requests": map[string]any{"cpu": "30m", "memory": "64Mi"},
				"limits":   map[string]any{"cpu": "200m", "memory": "200Mi"},
			},
		},
		"prometheus-node-exporter": map[string]any{
			"resources": map[string]any{
				"requests": map[string]any{"cpu": "20m", "memory": "32Mi"},
				"limits":   map[string]any{"cpu": "150m", "memory": "128Mi"},
			},
		},
	}
	applyKubectlHookImageOverride(values)
	return values
}

// applyKubectlHookImageOverride 按环境变量改写 chart 内 kubectl hook 使用的镜像。
// 监控与告警驱动 chart 都带有 patch-sa hook，默认镜像（kuberlr）在比它新的 Kubernetes 上
// 找不到匹配的 kubectl，需要指向可用的 kubectl 镜像。
func applyKubectlHookImageOverride(values map[string]any) {
	repository := strings.TrimSpace(config.Get("OBSERVABILITY_KUBECTL_REPOSITORY", ""))
	if repository == "" {
		return
	}
	kubectl := map[string]any{"repository": repository}
	if tag := strings.TrimSpace(config.Get("OBSERVABILITY_KUBECTL_TAG", "")); tag != "" {
		kubectl["tag"] = tag
	}
	values["global"] = map[string]any{"kubectl": kubectl}
}

func loggingChartValues() map[string]any {
	smallResources := map[string]any{
		"requests": map[string]any{"cpu": "20m", "memory": "64Mi"},
		"limits":   map[string]any{"cpu": "300m", "memory": "300Mi"},
	}
	return map[string]any{
		"disablePvc": true,
		"resources": map[string]any{
			"requests": map[string]any{"cpu": "20m", "memory": "64Mi"},
			"limits":   map[string]any{"cpu": "300m", "memory": "256Mi"},
		},
		"logging": map[string]any{
			"enabled":           true,
			"controlNamespace":  loggingNamespace,
			"fluentdDisabled":   false,
			"fluentbitDisabled": false,
			"fluentbit": map[string]any{
				"resources": map[string]any{
					"requests": map[string]any{"cpu": "20m", "memory": "64Mi"},
					"limits":   map[string]any{"cpu": "200m", "memory": "200Mi"},
				},
			},
			"fluentd": map[string]any{
				"resources": smallResources,
			},
		},
		"fluentbit": map[string]any{"resources": smallResources},
		"fluentd":   map[string]any{"resources": smallResources},
	}
}

func registerObservabilityStackRoutes(h *server.Hertz) {
	h.GET("/api/observability/stacks", observabilityStacksHandler)
	h.POST("/api/observability/stacks/install", observabilityStackActionHandler("install"))
	h.POST("/api/observability/stacks/uninstall", observabilityStackActionHandler("uninstall"))
	// 卸载组件后 CRD 默认保留；删除 CRD 会连带删除告警规则、日志流水线等自定义资源。
	h.POST("/api/observability/stacks/remove-crds", observabilityStackActionHandler("remove-crds"))
	// 修改组件的 chart 配置（目前为集群级默认通知 alertmanager.config）。
	h.POST("/api/observability/stacks/configure", observabilityStackActionHandler("configure"))
}

func observabilityStacksHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	stacks, err := queryObservabilityStacksWithClients(requestCtx, clients)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	for _, component := range observabilityComponents {
		if status, ok := stacks[component].(map[string]any); ok {
			if job, exists := stackJobSnapshot(cluster, component); exists {
				status["job"] = job
			}
		}
	}
	response.OK(c, stacks)
}

func observabilityStackActionHandler(action string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		// 安装、卸载与删除 CRD 的权限由网关 RBAC 判定（monitoringstacks 的 update/delete），
		// 与 Rancher 一致：集群所有者即可操作，不限于平台管理员。
		body, err := decodeStackBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		cluster := mapString(body, "cluster", "")
		if cluster == "" {
			cluster = strings.TrimSpace(string(c.Query("cluster")))
		}
		component := strings.ToLower(mapString(body, "component", ""))
		if cluster == "" || component == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 cluster 或 component")
			return
		}
		if action == "configure" && component == "all" {
			response.Fail(c, http.StatusBadRequest, "修改配置需要指定具体组件")
			return
		}
		version := mapString(body, "version", "")
		overrides, err := stackOverridesFromBody(body)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		components := []string{component}
		if component == "all" {
			components = []string{"monitoring", "logging"}
			if version != "" {
				response.Fail(c, http.StatusBadRequest, "component=all 不支持统一 version，请分别指定组件版本")
				return
			}
		} else if !slices.Contains(observabilityComponents, component) {
			response.Fail(c, http.StatusBadRequest, "component 必须为 monitoring、logging、alerting-drivers 或 all")
			return
		}
		requestCtx := observabilityRequestContext(ctx, c)
		if _, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster); err != nil {
			failObservabilityRequest(c, err)
			return
		}
		for _, item := range components {
			if version != "" {
				specs, specErr := observabilityChartSpecs(item)
				if specErr != nil {
					response.Fail(c, http.StatusBadRequest, specErr.Error())
					return
				}
				if version != specs[0].Version {
					response.Fail(c, http.StatusBadRequest, fmt.Sprintf("%s 仅支持 Rancher v2.11 对齐版本 %s", item, specs[0].Version))
					return
				}
			}
			if stackJobRunning(cluster, item) {
				response.Fail(c, http.StatusConflict, fmt.Sprintf("%s 的 %s 任务正在进行中", cluster, item))
				return
			}
		}
		identity := middleware.IdentityFromContext(requestCtx)
		jobs := make([]stackJob, 0, len(components))
		for _, item := range components {
			job, ok := beginStackJob(cluster, item, action, version)
			if !ok {
				response.Fail(c, http.StatusConflict, fmt.Sprintf("%s 的 %s 任务正在进行中", cluster, item))
				return
			}
			jobs = append(jobs, job)
			go runObservabilityStackJob(cluster, item, action, version, identity, overrides)
		}
		response.OK(c, map[string]any{
			"status": "Pending",
			"jobs":   jobs,
		})
	}
}

// stackOverridesFromBody 读取请求体中的 values：以点路径为键的用户覆盖值。
func stackOverridesFromBody(body map[string]any) (map[string]any, error) {
	raw, _ := body["values"].(map[string]any)
	overrides := map[string]any{}
	for key, value := range raw {
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, fmt.Errorf("values 的键不能为空")
		}
		overrides[key] = value
	}
	return overrides, nil
}

func decodeStackBody(c *app.RequestContext) (map[string]any, error) {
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

func observabilityRequestContext(ctx context.Context, c *app.RequestContext) context.Context {
	return middleware.WithIdentityGroups(
		ctx,
		string(c.GetHeader(middleware.HeaderAuthUser)),
		middleware.RolesFromRequest(c),
		middleware.GroupsFromRequest(c),
	)
}

func stackJobKey(cluster, component string) string {
	return strings.TrimSpace(cluster) + "|" + strings.TrimSpace(component)
}

func stackJobSnapshot(cluster, component string) (stackJob, bool) {
	stackJobMu.Lock()
	defer stackJobMu.Unlock()
	job, ok := stackJobs[stackJobKey(cluster, component)]
	return job, ok
}

func stackJobRunning(cluster, component string) bool {
	job, ok := stackJobSnapshot(cluster, component)
	return ok && job.Status == "Pending"
}

func beginStackJob(cluster, component, action, version string) (stackJob, bool) {
	stackJobMu.Lock()
	defer stackJobMu.Unlock()
	key := stackJobKey(cluster, component)
	if existing, ok := stackJobs[key]; ok && existing.Status == "Pending" {
		return existing, false
	}
	job := stackJob{
		Cluster:   cluster,
		Component: component,
		Action:    action,
		Status:    "Pending",
		Message:   fmt.Sprintf("%s 任务已进入队列", action),
		Version:   version,
		StartedAt: time.Now().Format(time.RFC3339),
	}
	stackJobs[key] = job
	return job, true
}

func finishStackJob(cluster, component, action string, err error) {
	stackJobMu.Lock()
	defer stackJobMu.Unlock()
	key := stackJobKey(cluster, component)
	job := stackJobs[key]
	job.FinishedAt = time.Now().Format(time.RFC3339)
	if err != nil {
		job.Status = "Failed"
		job.Message = err.Error()
	} else {
		job.Status = "Succeeded"
		switch action {
		case "install":
			job.Message = "组件安装完成"
		case "remove-crds":
			job.Message = "CRD 删除完成"
		case "configure":
			job.Message = "组件配置已更新"
		default:
			job.Message = "组件卸载完成，命名空间与自定义资源已保留"
		}
	}
	stackJobs[key] = job
}

func runObservabilityStackJob(cluster, component, action, version string, identity *middleware.RequestIdentity, overrides map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), monitoringStackTimeout+time.Minute)
	defer cancel()
	if identity != nil {
		ctx = middleware.WithIdentityGroups(ctx, identity.Actor, identity.Roles, identity.Groups)
	}
	var err error
	switch action {
	case "install":
		if installErr := installObservabilityComponent(ctx, cluster, component, version, overrides); installErr != nil {
			err = installErr
			break
		}
		clients, clientsErr := kubeclient.ClientsForClusterFromContext(ctx, cluster)
		if clientsErr != nil {
			err = clientsErr
			break
		}
		switch component {
		case "monitoring":
			err = ensureMonitoringUIViewAccess(ctx, clients)
		case "logging":
			err = configureLoggingPipeline(ctx, clients, cluster)
		}
	case "uninstall":
		err = uninstallObservabilityComponent(ctx, cluster, component)
	case "remove-crds":
		err = removeObservabilityCRDs(ctx, cluster, component)
	case "configure":
		err = configureObservabilityComponent(ctx, cluster, component, overrides)
	default:
		err = fmt.Errorf("不支持的操作 %s", action)
	}
	if err != nil {
		logger.Printf("[observability] %s %s/%s 失败: %v", action, cluster, component, err)
	}
	finishStackJob(cluster, component, action, err)
}

func queryObservabilityStacks(ctx context.Context, cluster string) (map[string]any, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	return queryObservabilityStacksWithClients(ctx, clients)
}

func queryObservabilityStacksWithClients(ctx context.Context, clients *kubeclient.Clients) (map[string]any, error) {
	if clients == nil || clients.Kube == nil {
		return nil, fmt.Errorf("Kubernetes 客户端不可用")
	}
	stacks := map[string]any{}
	for _, component := range observabilityComponents {
		status, err := queryComponentStatus(ctx, clients, component)
		if err != nil {
			return nil, err
		}
		stacks[component] = status
	}
	return stacks, nil
}

// platformStatusClients 返回读取组件安装状态（Helm release）所用的平台身份客户端；
// 构造失败时退回调用者身份，由下游 RBAC 给出拒绝原因。
var platformStatusClients = defaultPlatformStatusClients

func defaultPlatformStatusClients(clients *kubeclient.Clients) *kubeclient.Clients {
	if platform, err := clients.AsPlatform(); err == nil && platform != nil {
		return platform
	}
	return clients
}

func queryComponentStatus(ctx context.Context, clients *kubeclient.Clients, component string) (map[string]any, error) {
	namespace := monitoringNamespace
	releaseName := "rancher-monitoring"
	requiredCRDs := map[string][]string{
		"monitoring.coreos.com/v1":       {"prometheuses", "alertmanagers", "prometheusrules", "servicemonitors", "podmonitors"},
		"monitoring.coreos.com/v1alpha1": {"alertmanagerconfigs"},
	}
	componentStatus := map[string]any{
		"component":        component,
		"version":          "",
		"installed":        false,
		"ready":            false,
		"crds":             map[string]any{},
		"deployments":      []map[string]any{},
		"workloads":        []map[string]any{},
		"ingestConfigured": false,
		"error":            "",
		"crdsInstalled":    false,
		"releaseStatus":    "",
		"userOverrides":    map[string]any{},
	}
	workloadSelector := ""
	if component == "logging" {
		namespace = loggingNamespace
		releaseName = "rancher-logging"
		requiredCRDs = map[string][]string{
			"logging.banzaicloud.io/v1beta1": {"loggings", "flows", "clusterflows", "outputs", "clusteroutputs"},
		}
	} else if component == "alerting-drivers" {
		// 驱动与 Monitoring 同在 cattle-monitoring-system，只统计属于驱动的两个工作负载。
		namespace = monitoringNamespace
		releaseName = "rancher-alerting-drivers"
		requiredCRDs = nil
		workloadSelector = "app.kubernetes.io/name in (prom2teams,sachet)"
	}
	present := map[string]bool{}
	missing := make([]string, 0)
	var discoveryErr error
	for groupVersion, resources := range requiredCRDs {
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
	// 与 Rancher 一致：组件是否已安装以主 chart 的 Helm release 为准。
	// 卸载组件后 CRD 会保留（crdsInstalled），但不再算作已安装。
	// release 记录保存在组件命名空间的 Secret 里，集群成员没有读取权限；
	// 「是否已安装」是与用户无关的集群事实，因此用平台身份读取，用户身份只用于其可见的工作负载。
	platform := platformStatusClients(clients)
	version, releaseStatus, versionErr := helmReleaseVersion(ctx, platform.Kube, namespace, releaseName)
	installed := versionErr == nil
	// 没有 CRD 要求的组件（告警驱动）不适用该项。
	crdsInstalled := len(requiredCRDs) == 0 || len(missing) == 0 && len(present) > 0
	componentStatus["installed"] = installed
	componentStatus["crdsInstalled"] = crdsInstalled
	componentStatus["releaseStatus"] = releaseStatus
	componentStatus["crds"] = map[string]any{
		"present": present,
		"missing": missing,
	}

	deploymentRows, deploymentErr := stackDeployments(ctx, clients.Kube, namespace, workloadSelector)
	workloadRows, statefulErr := stackWorkloads(ctx, clients.Kube, namespace, workloadSelector, deploymentRows)
	componentStatus["deployments"] = deploymentRows
	componentStatus["workloads"] = workloadRows
	allReady := installed && len(workloadRows) > 0
	for _, row := range workloadRows {
		ready, _ := row["ready"].(bool)
		if !ready {
			allReady = false
			break
		}
	}
	componentStatus["ready"] = allReady
	var statusErr error
	if discoveryErr != nil {
		statusErr = discoveryErr
	} else if deploymentErr != nil {
		statusErr = deploymentErr
	} else if statefulErr != nil {
		statusErr = statefulErr
	}
	if statusErr != nil {
		componentStatus["error"] = statusErr.Error()
	}

	if versionErr == nil {
		componentStatus["version"] = version
		componentStatus["userOverrides"] = helmReleaseUserOverrides(ctx, platform.Kube, namespace, releaseName)
	} else if !apierrors.IsNotFound(versionErr) && componentStatus["error"] == "" {
		componentStatus["error"] = versionErr.Error()
	}
	if component == "logging" {
		componentStatus["ingestConfigured"] = loggingPipelineConfigured(ctx, clients)
	}
	if component == "alerting-drivers" {
		// 与 Rancher Receiver 表单一致：驱动安装后 webhook 可直接使用这两个预设地址。
		componentStatus["webhookPresets"] = map[string]any{
			"msTeams": alertingDriversMSTeamsURL, "alibabaSMS": alertingDriversAlibabaSMSURL,
		}
	}
	return componentStatus, nil
}

func stackDeployments(ctx context.Context, client kubernetes.Interface, namespace, selector string) ([]map[string]any, error) {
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

func stackWorkloads(ctx context.Context, client kubernetes.Interface, namespace, selector string, deploymentRows []map[string]any) ([]map[string]any, error) {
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
	return rows, nil
}

// helmReleaseVersion 返回主 chart 当前 release 的 chart 版本与状态；release 不存在时返回 NotFound。
func helmReleaseVersion(ctx context.Context, client kubernetes.Interface, namespace, releaseName string) (string, string, error) {
	secret, found, err := latestHelmReleaseSecret(ctx, client, namespace, releaseName)
	if err != nil {
		return "", "", err
	}
	if !found {
		return "", "", &apierrors.StatusError{ErrStatus: metav1.Status{
			Status:  metav1.StatusFailure,
			Code:    http.StatusNotFound,
			Reason:  metav1.StatusReasonNotFound,
			Message: fmt.Sprintf("Helm release %s/%s 不存在", namespace, releaseName),
		}}
	}
	version, status, _, decodeErr := decodeHelmRelease(secret)
	if decodeErr != nil {
		return "", "", decodeErr
	}
	return version, status, nil
}

// helmReleaseUserOverrides 返回主 chart release values 中记录的用户覆盖值。
func helmReleaseUserOverrides(ctx context.Context, client kubernetes.Interface, namespace, releaseName string) map[string]any {
	overrides := map[string]any{}
	secret, found, err := latestHelmReleaseSecret(ctx, client, namespace, releaseName)
	if err != nil || !found {
		return overrides
	}
	_, _, config, err := decodeHelmRelease(secret)
	if err != nil {
		return overrides
	}
	return stackOverridesFromRelease(&release.Release{Config: config})
}

// latestHelmReleaseSecret 返回版本号最大的、可解析的 Helm release Secret。
func latestHelmReleaseSecret(ctx context.Context, client kubernetes.Interface, namespace, releaseName string) (corev1.Secret, bool, error) {
	list, err := client.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "owner=helm,name=" + releaseName,
	})
	if err != nil {
		return corev1.Secret{}, false, err
	}
	if len(list.Items) == 0 {
		return corev1.Secret{}, false, nil
	}
	sort.Slice(list.Items, func(i, j int) bool {
		left, _ := strconv.Atoi(list.Items[i].Labels["version"])
		right, _ := strconv.Atoi(list.Items[j].Labels["version"])
		return left > right
	})
	var lastErr error
	for _, secret := range list.Items {
		if _, _, _, decodeErr := decodeHelmRelease(secret); decodeErr == nil {
			return secret, true, nil
		} else {
			lastErr = decodeErr
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("无法解析 Helm release %s/%s", namespace, releaseName)
	}
	return corev1.Secret{}, false, lastErr
}

func decodeHelmRelease(secret corev1.Secret) (string, string, map[string]any, error) {
	encoded := strings.TrimSpace(string(secret.Data["release"]))
	if encoded == "" {
		return "", "", nil, fmt.Errorf("Helm release Secret 缺少 release 数据")
	}
	compressed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", "", nil, fmt.Errorf("解码 Helm release 失败: %w", err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return "", "", nil, fmt.Errorf("解压 Helm release 失败: %w", err)
	}
	defer reader.Close()
	var parsed struct {
		Name   string         `json:"name"`
		Config map[string]any `json:"config"`
		Info   struct {
			Status string `json:"status"`
		} `json:"info"`
		Chart struct {
			Metadata struct {
				Version string `json:"version"`
			} `json:"metadata"`
		} `json:"chart"`
	}
	if err := json.NewDecoder(reader).Decode(&parsed); err != nil {
		return "", "", nil, fmt.Errorf("解析 Helm release 失败: %w", err)
	}
	if parsed.Name != "" && parsed.Name != secret.Labels["name"] {
		return "", "", nil, fmt.Errorf("Helm release Secret 名称不一致")
	}
	return parsed.Chart.Metadata.Version, parsed.Info.Status, parsed.Config, nil
}

func monitoringUIAccessClusterRole() *rbacv1.ClusterRole {
	return &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name: monitoringUIAccessRoleName,
			Labels: map[string]string{
				"kcloude.io/managed":                          "true",
				"rbac.authorization.k8s.io/aggregate-to-view": "true",
				"rbac.authorization.k8s.io/aggregate-to-edit": "true",
			},
		},
		Rules: []rbacv1.PolicyRule{
			{
				APIGroups: []string{""},
				Resources: []string{"services/proxy"},
				ResourceNames: []string{
					"http:rancher-monitoring-prometheus:9090",
					"https:rancher-monitoring-prometheus:9090",
					"http:rancher-monitoring-alertmanager:9093",
					"https:rancher-monitoring-alertmanager:9093",
					"http:rancher-monitoring-grafana:80",
					"https:rancher-monitoring-grafana:80",
				},
				Verbs: []string{"get", "create"},
			},
			{
				APIGroups:     []string{""},
				Resources:     []string{"endpoints"},
				ResourceNames: []string{"rancher-monitoring-prometheus", "rancher-monitoring-alertmanager", "rancher-monitoring-grafana"},
				Verbs:         []string{"list"},
			},
		},
	}
}

func ensureMonitoringUIViewAccess(ctx context.Context, clients *kubeclient.Clients) error {
	if clients == nil || clients.Kube == nil {
		return fmt.Errorf("Kubernetes 客户端不可用")
	}
	desired := monitoringUIAccessClusterRole()
	existing, err := clients.Kube.RbacV1().ClusterRoles().Get(ctx, desired.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = clients.Kube.RbacV1().ClusterRoles().Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	existing.Labels = desired.Labels
	existing.Rules = desired.Rules
	_, err = clients.Kube.RbacV1().ClusterRoles().Update(ctx, existing, metav1.UpdateOptions{})
	return err
}

func loggingPipelineConfigured(ctx context.Context, clients *kubeclient.Clients) bool {
	if clients == nil || clients.Dynamic == nil {
		return false
	}
	if _, err := clients.Dynamic.Resource(gvrLoggingClusterOutputs).Namespace(loggingNamespace).Get(ctx, loggingDefaultOutputName, metav1.GetOptions{}); err != nil {
		return false
	}
	if _, err := clients.Dynamic.Resource(gvrLoggingClusterFlows).Namespace(loggingNamespace).Get(ctx, loggingDefaultFlowName, metav1.GetOptions{}); err != nil {
		return false
	}
	return true
}

func configureLoggingPipeline(ctx context.Context, clients *kubeclient.Clients, cluster string) error {
	brokers := strings.TrimSpace(config.Get("LOGGING_KAFKA_BROKERS", ""))
	if brokers == "" {
		return nil
	}
	if clients == nil || clients.Dynamic == nil {
		return fmt.Errorf("Kubernetes dynamic 客户端不可用")
	}
	topic := strings.TrimSpace(config.Get("KCLOUDE_LOG_TOPIC", "kcloudde.logs"))
	if topic == "" {
		topic = "kcloudde.logs"
	}
	output := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "logging.banzaicloud.io/v1beta1",
		"kind":       "ClusterOutput",
		"metadata": map[string]any{
			"name":      loggingDefaultOutputName,
			"namespace": loggingNamespace,
			"labels":    map[string]any{"kcloude.io/managed": "true"},
		},
		"spec": map[string]any{
			"kafka": map[string]any{
				"brokers":       brokers,
				"default_topic": topic,
				"format":        map[string]any{"type": "json"},
				// 日志中心按近实时检索设计：按 1 分钟分块、关块后尽快刷写，
				// 不沿用 operator 默认的 10 分钟一批；fluentd 重启时把缓冲写盘。
				"buffer": map[string]any{
					"timekey":           "1m",
					"timekey_wait":      "5s",
					"flush_mode":        "interval",
					"flush_interval":    "30s",
					"flush_at_shutdown": true,
					"retry_forever":     true,
					// kafka2 输出把整个缓冲块作为一次请求发送，块必须小于 Kafka 单条请求上限
					// （默认 1MB）。operator 默认的块上限远大于此，超限的块会投递失败并堵住后面的日志。
					"chunk_limit_size": "512k",
				},
			},
		},
	}}
	if err := upsertUnstructured(ctx, clients, gvrLoggingClusterOutputs, loggingNamespace, output); err != nil {
		return fmt.Errorf("配置日志 Kafka ClusterOutput 失败: %w", err)
	}
	flow := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "logging.banzaicloud.io/v1beta1",
		"kind":       "ClusterFlow",
		"metadata": map[string]any{
			"name":      loggingDefaultFlowName,
			"namespace": loggingNamespace,
			"labels":    map[string]any{"kcloude.io/managed": "true"},
		},
		"spec": map[string]any{
			"match":            []any{map[string]any{"select": map[string]any{}}},
			"globalOutputRefs": []any{loggingDefaultOutputName},
			"filters": []any{
				map[string]any{
					"record_transformer": map[string]any{
						"records": []any{map[string]any{"cluster": cluster}},
					},
				},
			},
		},
	}}
	if err := upsertUnstructured(ctx, clients, gvrLoggingClusterFlows, loggingNamespace, flow); err != nil {
		return fmt.Errorf("配置日志默认 ClusterFlow 失败: %w", err)
	}
	return nil
}

func upsertUnstructured(ctx context.Context, clients *kubeclient.Clients, gvr schema.GroupVersionResource, namespace string, desired *unstructured.Unstructured) error {
	resource := clients.Dynamic.Resource(gvr).Namespace(namespace)
	existing, err := resource.Get(ctx, desired.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = resource.Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	desired.SetResourceVersion(existing.GetResourceVersion())
	_, err = resource.Update(ctx, desired, metav1.UpdateOptions{})
	return err
}

func failObservabilityRequest(c *app.RequestContext, err error) {
	status := http.StatusInternalServerError
	switch {
	case apierrors.IsForbidden(err):
		status = http.StatusForbidden
	case apierrors.IsUnauthorized(err):
		status = http.StatusUnauthorized
	case apierrors.IsNotFound(err):
		status = http.StatusNotFound
	case apierrors.IsConflict(err), apierrors.IsAlreadyExists(err):
		status = http.StatusConflict
	case apierrors.IsBadRequest(err), apierrors.IsInvalid(err):
		status = http.StatusBadRequest
	default:
		message := err.Error()
		switch {
		case strings.Contains(message, "缺少"), strings.Contains(message, "无效"), strings.Contains(message, "必须"), strings.Contains(message, "不支持"):
			status = http.StatusBadRequest
		case strings.Contains(message, "未安装"), strings.Contains(message, "未配置"):
			status = http.StatusPreconditionFailed
		case strings.Contains(message, "不可访问"), strings.Contains(message, "失败"):
			status = http.StatusBadGateway
		}
	}
	response.Fail(c, status, err.Error())
}
