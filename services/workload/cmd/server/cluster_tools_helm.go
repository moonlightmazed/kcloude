package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextensionsclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"kcloude/kcloude-common/config"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/netguard"
)

const (
	clusterToolStackTimeout   = 10 * time.Minute
	clusterToolUninstallWait  = 90 * time.Second
	clusterToolCRDDeleteWait  = 90 * time.Second
	clusterToolPollInterval   = 2 * time.Second
	clusterToolMonitoringNS   = "cattle-monitoring-system"
	clusterToolLoggingNS      = "cattle-logging-system"
	clusterToolMonitoringRole = "kcloude-monitoring-ui-access"
	clusterToolGrafanaService = "rancher-monitoring-grafana"
)

type chartSpec struct {
	Name      string
	Version   string
	URL       string
	Namespace string
}

func monitoringChartValues() map[string]any {
	values := map[string]any{
		"prometheus-adapter": map[string]any{
			"enabled": true,
			"prometheus": map[string]any{
				"url":  "http://rancher-monitoring-prometheus.cattle-monitoring-system.svc",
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
			"controlNamespace":  clusterToolLoggingNS,
			"fluentdDisabled":   false,
			"fluentbitDisabled": false,
			"fluentbit": map[string]any{
				"resources": map[string]any{
					"requests": map[string]any{"cpu": "20m", "memory": "64Mi"},
					"limits":   map[string]any{"cpu": "200m", "memory": "200Mi"},
				},
			},
			"fluentd": map[string]any{"resources": smallResources},
		},
		"fluentbit": map[string]any{"resources": smallResources},
		"fluentd":   map[string]any{"resources": smallResources},
	}
}

func downloadClusterToolChart(ctx context.Context, spec chartSpec) (*chart.Chart, error) {
	if _, err := netguard.ValidateURL(ctx, spec.URL); err != nil {
		return nil, fmt.Errorf("chart URL 被安全策略拒绝: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := netguard.SafeHTTPClient(60 * time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载 chart %s 失败: %w", spec.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("下载 chart %s 失败: HTTP %d", spec.Name, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	loaded, err := loader.LoadArchive(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("解析 chart %s 失败: %w", spec.Name, err)
	}
	return loaded, nil
}

func ensureClusterToolNamespace(ctx context.Context, cluster, namespace string) error {
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	namespaces := clients.Kube.CoreV1().Namespaces()
	existing, err := namespaces.Get(ctx, namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: namespace, Labels: map[string]string{"name": namespace, clusterToolNamespaceLabel: clusterToolSystemNamespace},
		}}, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	if existing.Labels[clusterToolNamespaceLabel] != "" {
		return nil
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"labels": map[string]string{clusterToolNamespaceLabel: clusterToolSystemNamespace}}})
	if err != nil {
		return err
	}
	_, err = namespaces.Patch(ctx, namespace, types.MergePatchType, patch, metav1.PatchOptions{})
	return err
}

func isClusterToolHelmNotFound(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "release: not found")
}

func ensureClusterToolChart(ctx context.Context, cluster string, tool clusterToolSpec, spec chartSpec, loaded *chart.Chart, overrides map[string]any) error {
	if err := ensureClusterToolNamespace(ctx, cluster, spec.Namespace); err != nil {
		return fmt.Errorf("准备 chart %s 命名空间 %s 失败: %w", spec.Name, spec.Namespace, err)
	}
	cfg, err := newHelmConfiguration(ctx, cluster, spec.Namespace)
	if err != nil {
		return err
	}
	history, err := action.NewHistory(cfg).Run(spec.Name)
	if err != nil && !isClusterToolHelmNotFound(err) {
		return fmt.Errorf("读取 chart %s 历史失败: %w", spec.Name, err)
	}
	if len(history) == 0 {
		values, err := clusterToolValues(tool, cluster, overrides)
		if err != nil {
			return err
		}
		install := action.NewInstall(cfg)
		install.ReleaseName = spec.Name
		install.Namespace = spec.Namespace
		install.CreateNamespace = true
		install.Wait = true
		install.Timeout = clusterToolStackTimeout
		install.Description = "Installed by Kcloude Cluster Tools"
		if _, err := install.RunWithContext(ctx, loaded, values); err != nil {
			return fmt.Errorf("安装 chart %s 失败: %w", spec.Name, err)
		}
		return nil
	}
	merged := clusterToolOverridesFromRelease(history[0])
	for key, value := range overrides {
		merged[key] = value
	}
	values, err := clusterToolValues(tool, cluster, merged)
	if err != nil {
		return err
	}
	upgrade := action.NewUpgrade(cfg)
	upgrade.Namespace = spec.Namespace
	upgrade.Wait = true
	upgrade.Timeout = clusterToolStackTimeout
	upgrade.ResetValues = true
	upgrade.MaxHistory = 5
	upgrade.Description = "Upgraded by Kcloude Cluster Tools"
	if _, err := upgrade.RunWithContext(ctx, spec.Name, loaded, values); err != nil {
		return fmt.Errorf("升级 chart %s 失败: %w", spec.Name, err)
	}
	return nil
}

func installClusterTool(ctx context.Context, cluster string, tool clusterToolSpec, version string, overrides map[string]any) error {
	if err := sanitizeClusterToolOverrides(tool, overrides); err != nil {
		return err
	}
	specs := clusterToolChartSpecs(tool, version)
	for _, spec := range specs {
		loaded, err := downloadClusterToolChart(ctx, spec)
		if err != nil {
			return err
		}
		if err := ensureClusterToolChart(ctx, cluster, tool, spec, loaded, overrides); err != nil {
			return err
		}
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	switch tool.ID {
	case "monitoring":
		if err := ensureClusterToolMonitoringAccess(ctx, clients); err != nil {
			return err
		}
	case "logging":
		if err := configureClusterToolLoggingPipeline(ctx, clients, cluster); err != nil {
			return err
		}
	}
	return nil
}

func clusterToolMainSpec(tool clusterToolSpec, version string) chartSpec {
	specs := clusterToolChartSpecs(tool, version)
	return specs[len(specs)-1]
}

func uninstallClusterTool(ctx context.Context, cluster string, tool clusterToolSpec) error {
	main := clusterToolMainSpec(tool, tool.DefaultVersion)
	cfg, err := newHelmConfiguration(ctx, cluster, main.Namespace)
	if err != nil {
		return err
	}
	owned, err := clusterToolReleaseCustomResources(cfg, main.Name)
	if err != nil && !isClusterToolHelmNotFound(err) {
		return fmt.Errorf("读取 chart %s 历史失败: %w", main.Name, err)
	}
	uninstall := action.NewUninstall(cfg)
	uninstall.Wait = false
	uninstall.IgnoreNotFound = true
	uninstall.Description = "Uninstalled by Kcloude Cluster Tools"
	if _, err := uninstall.Run(main.Name); err != nil {
		return fmt.Errorf("卸载 chart %s 失败: %w", main.Name, err)
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := settleClusterToolCustomResources(ctx, clients, owned); err != nil {
		return err
	}
	return removeClusterToolManagedObjects(ctx, clients, tool.ID)
}

type clusterToolReleaseResource struct {
	GVR       schema.GroupVersionResource
	Namespace string
	Name      string
}

var clusterToolOperatorFinalizerKinds = map[string]bool{
	"Prometheus": true, "Alertmanager": true, "ThanosRuler": true, "PrometheusAgent": true, "Logging": true,
}

func clusterToolReleaseCustomResources(cfg *action.Configuration, releaseName string) ([]clusterToolReleaseResource, error) {
	rel, err := cfg.Releases.Last(releaseName)
	if err != nil {
		return nil, err
	}
	out := make([]clusterToolReleaseResource, 0, 4)
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(rel.Manifest), 4096)
	for {
		document := map[string]any{}
		if err := decoder.Decode(&document); err != nil {
			if err == io.EOF {
				break
			}
			continue
		}
		kind := strings.TrimSpace(fmt.Sprint(document["kind"]))
		if !clusterToolOperatorFinalizerKinds[kind] {
			continue
		}
		gv, err := schema.ParseGroupVersion(strings.TrimSpace(fmt.Sprint(document["apiVersion"])))
		if err != nil {
			continue
		}
		metadata, _ := document["metadata"].(map[string]any)
		name := strings.TrimSpace(fmt.Sprint(metadata["name"]))
		if name == "" || name == "<nil>" {
			continue
		}
		plural := strings.ToLower(kind) + "s"
		if strings.HasSuffix(kind, "s") {
			plural = strings.ToLower(kind) + "es"
		}
		out = append(out, clusterToolReleaseResource{
			GVR: gv.WithResource(plural), Namespace: strings.TrimSpace(fmt.Sprint(metadata["namespace"])), Name: name,
		})
	}
	return out, nil
}

func clusterToolExistingResources(ctx context.Context, clients *kubeclient.Clients, items []clusterToolReleaseResource) ([]clusterToolReleaseResource, error) {
	if clients == nil || clients.Dynamic == nil {
		return nil, fmt.Errorf("Kubernetes dynamic 客户端不可用")
	}
	pending := make([]clusterToolReleaseResource, 0, len(items))
	for _, item := range items {
		_, err := clients.Dynamic.Resource(item.GVR).Namespace(item.Namespace).Get(ctx, item.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("读取 %s %s/%s 失败: %w", item.GVR.Resource, item.Namespace, item.Name, err)
		}
		pending = append(pending, item)
	}
	return pending, nil
}

func settleClusterToolCustomResources(ctx context.Context, clients *kubeclient.Clients, owned []clusterToolReleaseResource) error {
	if len(owned) == 0 {
		return nil
	}
	pending := owned
	deadline := time.Now().Add(clusterToolUninstallWait)
	for len(pending) > 0 && time.Now().Before(deadline) {
		if err := sleepClusterTool(ctx, clusterToolPollInterval); err != nil {
			return err
		}
		var err error
		if pending, err = clusterToolExistingResources(ctx, clients, pending); err != nil {
			return err
		}
	}
	if len(pending) == 0 {
		return nil
	}
	for _, item := range pending {
		_, err := clients.Dynamic.Resource(item.GVR).Namespace(item.Namespace).Patch(ctx, item.Name,
			types.MergePatchType, []byte(`{"metadata":{"finalizers":null}}`), metav1.PatchOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("清理 %s %s/%s 的 finalizer 失败: %w", item.GVR.Resource, item.Namespace, item.Name, err)
		}
	}
	deadline = time.Now().Add(clusterToolUninstallWait)
	for len(pending) > 0 && time.Now().Before(deadline) {
		if err := sleepClusterTool(ctx, clusterToolPollInterval); err != nil {
			return err
		}
		var err error
		if pending, err = clusterToolExistingResources(ctx, clients, pending); err != nil {
			return err
		}
	}
	if len(pending) > 0 {
		names := make([]string, 0, len(pending))
		for _, item := range pending {
			names = append(names, fmt.Sprintf("%s %s/%s", item.GVR.Resource, item.Namespace, item.Name))
		}
		return fmt.Errorf("以下资源仍处于删除中: %s", strings.Join(names, ", "))
	}
	return nil
}

func removeClusterToolManagedObjects(ctx context.Context, clients *kubeclient.Clients, toolID string) error {
	if clients == nil || clients.Kube == nil {
		return fmt.Errorf("Kubernetes 客户端不可用")
	}
	switch toolID {
	case "monitoring":
		role, err := clients.Kube.RbacV1().ClusterRoles().Get(ctx, clusterToolMonitoringRole, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if role.Labels[clusterToolManagedLabel] != "true" {
			return nil
		}
		return clients.Kube.RbacV1().ClusterRoles().Delete(ctx, role.Name, metav1.DeleteOptions{})
	case "logging":
		targets := []struct {
			gvr  schema.GroupVersionResource
			name string
		}{
			{gvrClusterToolLoggingOutputs, clusterToolLoggingOutput},
			{gvrClusterToolLoggingFlows, clusterToolLoggingFlow},
		}
		for _, target := range targets {
			resource := clients.Dynamic.Resource(target.gvr).Namespace(clusterToolLoggingNS)
			existing, err := resource.Get(ctx, target.name, metav1.GetOptions{})
			if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
				continue
			}
			if err != nil {
				return err
			}
			if existing.GetLabels()[clusterToolManagedLabel] != "true" {
				continue
			}
			if err := resource.Delete(ctx, target.name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("删除 %s %s 失败: %w", target.gvr.Resource, target.name, err)
			}
		}
	}
	return nil
}

func removeClusterToolCRDs(ctx context.Context, cluster string, tool clusterToolSpec) error {
	if tool.CRDChartName == "" {
		return fmt.Errorf("%s 没有独立的 CRD chart，无需删除 CRD", tool.ID)
	}
	main := clusterToolMainSpec(tool, tool.DefaultVersion)
	crdChart := clusterToolChartSpecs(tool, tool.DefaultVersion)[0]
	cfg, err := newHelmConfiguration(ctx, cluster, crdChart.Namespace)
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	platform := clusterToolPlatformClients(clients)
	if _, status, versionErr := helmReleaseVersion(ctx, platform.Kube, main.Namespace, main.Name); versionErr == nil {
		return fmt.Errorf("%s 主组件仍处于安装状态（%s），请先卸载主组件再删除 CRD", tool.ID, status)
	}
	history, err := action.NewHistory(cfg).Run(crdChart.Name)
	if err != nil && !isClusterToolHelmNotFound(err) {
		return fmt.Errorf("读取 chart %s 历史失败: %w", crdChart.Name, err)
	}
	if len(history) == 0 {
		return fmt.Errorf("%s 的 CRD chart 未安装", tool.ID)
	}
	loaded, err := downloadClusterToolChart(ctx, crdChart)
	if err != nil {
		return err
	}
	names, err := clusterToolCRDNamesFromChart(loaded)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("chart %s 中未找到 CRD 清单，已中止删除", crdChart.Name)
	}
	uninstall := action.NewUninstall(cfg)
	uninstall.Wait = true
	uninstall.Timeout = clusterToolStackTimeout
	uninstall.Description = "CRDs removed by Kcloude Cluster Tools"
	if _, err := uninstall.Run(crdChart.Name); err != nil {
		return fmt.Errorf("卸载 chart %s 失败: %w", crdChart.Name, err)
	}
	return deleteClusterToolCRDs(ctx, clients, names)
}

var (
	clusterToolCRDKindPattern = `(?im)^\s*kind:\s*["']?CustomResourceDefinition["']?\s*$`
	clusterToolCRDNamePattern = `(?m)^\s{2}name:\s*["']?([A-Za-z0-9][A-Za-z0-9.\-]*)["']?\s*$`
)

func clusterToolCRDNamesFromChart(loaded *chart.Chart) ([]string, error) {
	names := map[string]bool{}
	kindRe := mustCompileClusterToolRegexp(clusterToolCRDKindPattern)
	nameRe := mustCompileClusterToolRegexp(clusterToolCRDNamePattern)
	collect := func(raw []byte) {
		for _, document := range strings.Split(string(raw), "\n---") {
			if !kindRe.MatchString(document) {
				continue
			}
			if match := nameRe.FindStringSubmatch(document); match != nil {
				names[match[1]] = true
			}
		}
	}
	for _, object := range loaded.CRDObjects() {
		if object.File != nil {
			collect(object.File.Data)
		}
	}
	for _, template := range loaded.Templates {
		collect(template.Data)
	}
	for _, file := range loaded.Files {
		if !strings.HasSuffix(file.Name, ".tgz") {
			continue
		}
		if err := collectClusterToolTarGzip(file.Data, collect); err != nil {
			return nil, fmt.Errorf("解析 %s 中的 CRD 清单失败: %w", file.Name, err)
		}
	}
	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

func mustCompileClusterToolRegexp(pattern string) *regexp.Regexp {
	return regexp.MustCompile(pattern)
}

func collectClusterToolTarGzip(raw []byte, collect func([]byte)) error {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer gz.Close()
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		lower := strings.ToLower(header.Name)
		if !strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml") {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(reader, 8<<20))
		if err != nil {
			return err
		}
		collect(data)
	}
}

func deleteClusterToolCRDs(ctx context.Context, clients *kubeclient.Clients, names []string) error {
	if clients == nil || clients.RestConfig == nil {
		return fmt.Errorf("Kubernetes 客户端不可用")
	}
	apiExtensions, err := apiextensionsclient.NewForConfig(clients.RestConfig)
	if err != nil {
		return fmt.Errorf("创建 CRD 客户端失败: %w", err)
	}
	stuck := make([]string, 0)
	for _, name := range names {
		definition, err := apiExtensions.ApiextensionsV1().CustomResourceDefinitions().Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("读取 CRD %s 失败: %w", name, err)
		}
		if definition.DeletionTimestamp == nil {
			if err := apiExtensions.ApiextensionsV1().CustomResourceDefinitions().Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("删除 CRD %s 失败: %w", name, err)
			}
		}
		if err := waitClusterToolCRDGone(ctx, clients, apiExtensions, definition); err != nil {
			stuck = append(stuck, name)
			logger.Printf("[workload] CRD %s 未能在限时内删除: %v", name, err)
		}
	}
	if len(stuck) > 0 {
		return fmt.Errorf("以下 CRD 仍在删除中，可稍后重试: %s", strings.Join(stuck, ", "))
	}
	return nil
}

func waitClusterToolCRDGone(ctx context.Context, clients *kubeclient.Clients, apiExtensions apiextensionsclient.Interface, definition *apiextensionsv1.CustomResourceDefinition) error {
	deadline := time.Now().Add(clusterToolCRDDeleteWait)
	cleaned := false
	for {
		_, err := apiExtensions.ApiextensionsV1().CustomResourceDefinitions().Get(ctx, definition.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if time.Now().After(deadline) {
			if cleaned {
				return fmt.Errorf("CRD %s 仍在删除中", definition.Name)
			}
			if err := clearClusterToolCRDFinalizers(ctx, clients, definition); err != nil {
				return err
			}
			cleaned = true
			deadline = time.Now().Add(clusterToolCRDDeleteWait)
		}
		if err := sleepClusterTool(ctx, clusterToolPollInterval); err != nil {
			return err
		}
	}
}

func clearClusterToolCRDFinalizers(ctx context.Context, clients *kubeclient.Clients, definition *apiextensionsv1.CustomResourceDefinition) error {
	if clients == nil || clients.Dynamic == nil {
		return fmt.Errorf("Kubernetes dynamic 客户端不可用")
	}
	version := ""
	for _, item := range definition.Spec.Versions {
		if item.Storage {
			version = item.Name
			break
		}
	}
	if version == "" && len(definition.Spec.Versions) > 0 {
		version = definition.Spec.Versions[0].Name
	}
	if version == "" {
		return nil
	}
	gvr := schema.GroupVersionResource{Group: definition.Spec.Group, Version: version, Resource: definition.Spec.Names.Plural}
	base := clients.Dynamic.Resource(gvr)
	var resource dynamic.ResourceInterface = base
	if definition.Spec.Scope == apiextensionsv1.NamespaceScoped {
		resource = base.Namespace(metav1.NamespaceAll)
	}
	list, err := resource.List(ctx, metav1.ListOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("列出 CRD %s 的自定义资源失败: %w", definition.Name, err)
	}
	for _, item := range list.Items {
		if item.GetDeletionTimestamp() == nil || len(item.GetFinalizers()) == 0 {
			continue
		}
		target := clients.Dynamic.Resource(gvr).Namespace(item.GetNamespace())
		if _, err := target.Patch(ctx, item.GetName(), types.MergePatchType,
			[]byte(`{"metadata":{"finalizers":null}}`), metav1.PatchOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("清理 %s %s/%s 的 finalizer 失败: %w", gvr.Resource, item.GetNamespace(), item.GetName(), err)
		}
	}
	return nil
}

func sleepClusterTool(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func helmReleaseVersion(ctx context.Context, client kubernetes.Interface, namespace, releaseName string) (string, string, error) {
	secret, found, err := latestHelmReleaseSecret(ctx, client, namespace, releaseName)
	if err != nil {
		return "", "", err
	}
	if !found {
		return "", "", &apierrors.StatusError{ErrStatus: metav1.Status{
			Status: metav1.StatusFailure, Code: http.StatusNotFound, Reason: metav1.StatusReasonNotFound,
			Message: fmt.Sprintf("Helm release %s/%s 不存在", namespace, releaseName),
		}}
	}
	version, status, _, decodeErr := decodeHelmRelease(secret)
	if decodeErr != nil {
		return "", "", decodeErr
	}
	return version, status, nil
}

func latestHelmReleaseSecret(ctx context.Context, client kubernetes.Interface, namespace, releaseName string) (corev1.Secret, bool, error) {
	list, err := client.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{LabelSelector: "owner=helm,name=" + releaseName})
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

func ensureClusterToolMonitoringAccess(ctx context.Context, clients *kubeclient.Clients) error {
	if clients == nil || clients.Kube == nil {
		return fmt.Errorf("Kubernetes 客户端不可用")
	}
	desired := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name: clusterToolMonitoringRole,
			Labels: map[string]string{
				clusterToolManagedLabel:                       "true",
				"rbac.authorization.k8s.io/aggregate-to-view": "true",
				"rbac.authorization.k8s.io/aggregate-to-edit": "true",
			},
		},
		Rules: []rbacv1.PolicyRule{
			{
				APIGroups: []string{""}, Resources: []string{"services/proxy"},
				ResourceNames: []string{
					"http:rancher-monitoring-prometheus:9090", "https:rancher-monitoring-prometheus:9090",
					"http:rancher-monitoring-alertmanager:9093", "https:rancher-monitoring-alertmanager:9093",
					"http:rancher-monitoring-grafana:80", "https:rancher-monitoring-grafana:80",
				},
				Verbs: []string{"get", "create"},
			},
			{
				APIGroups: []string{""}, Resources: []string{"endpoints"},
				ResourceNames: []string{"rancher-monitoring-prometheus", "rancher-monitoring-alertmanager", "rancher-monitoring-grafana"},
				Verbs:         []string{"list"},
			},
		},
	}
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

func clusterToolLoggingPipelineConfigured(ctx context.Context, clients *kubeclient.Clients) bool {
	if clients == nil || clients.Dynamic == nil {
		return false
	}
	if _, err := clients.Dynamic.Resource(gvrClusterToolLoggingOutputs).Namespace(clusterToolLoggingNS).Get(ctx, clusterToolLoggingOutput, metav1.GetOptions{}); err != nil {
		return false
	}
	if _, err := clients.Dynamic.Resource(gvrClusterToolLoggingFlows).Namespace(clusterToolLoggingNS).Get(ctx, clusterToolLoggingFlow, metav1.GetOptions{}); err != nil {
		return false
	}
	return true
}

func configureClusterToolLoggingPipeline(ctx context.Context, clients *kubeclient.Clients, cluster string) error {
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
		"apiVersion": "logging.banzaicloud.io/v1beta1", "kind": "ClusterOutput",
		"metadata": map[string]any{"name": clusterToolLoggingOutput, "namespace": clusterToolLoggingNS, "labels": map[string]any{clusterToolManagedLabel: "true"}},
		"spec": map[string]any{"kafka": map[string]any{
			"brokers": brokers, "default_topic": topic, "format": map[string]any{"type": "json"},
			"buffer": map[string]any{
				"timekey": "1m", "timekey_wait": "5s", "flush_mode": "interval", "flush_interval": "30s",
				"flush_at_shutdown": true, "retry_forever": true, "chunk_limit_size": "512k",
			},
		}},
	}}
	if err := upsertClusterToolUnstructured(ctx, clients, gvrClusterToolLoggingOutputs, clusterToolLoggingNS, output); err != nil {
		return fmt.Errorf("配置日志 Kafka ClusterOutput 失败: %w", err)
	}
	flow := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "logging.banzaicloud.io/v1beta1", "kind": "ClusterFlow",
		"metadata": map[string]any{"name": clusterToolLoggingFlow, "namespace": clusterToolLoggingNS, "labels": map[string]any{clusterToolManagedLabel: "true"}},
		"spec": map[string]any{
			"match":            []any{map[string]any{"select": map[string]any{}}},
			"globalOutputRefs": []any{clusterToolLoggingOutput},
			"filters":          []any{map[string]any{"record_transformer": map[string]any{"records": []any{map[string]any{"cluster": cluster}}}}},
		},
	}}
	if err := upsertClusterToolUnstructured(ctx, clients, gvrClusterToolLoggingFlows, clusterToolLoggingNS, flow); err != nil {
		return fmt.Errorf("配置日志默认 ClusterFlow 失败: %w", err)
	}
	return nil
}

func upsertClusterToolUnstructured(ctx context.Context, clients *kubeclient.Clients, gvr schema.GroupVersionResource, namespace string, desired *unstructured.Unstructured) error {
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
