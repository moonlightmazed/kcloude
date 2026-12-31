package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/release"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	memory "k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
)

type helmRESTClientGetter struct {
	config    *rest.Config
	namespace string
	discovery discovery.CachedDiscoveryInterface
}

func (g *helmRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	if g.config == nil {
		return nil, fmt.Errorf("Kubernetes REST 配置不可用")
	}
	copy := rest.CopyConfig(g.config)
	copy.Timeout = 0
	return copy, nil
}

func (g *helmRESTClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	if g.discovery != nil {
		return g.discovery, nil
	}
	config, err := g.ToRESTConfig()
	if err != nil {
		return nil, err
	}
	client, err := discovery.NewDiscoveryClientForConfig(config)
	if err != nil {
		return nil, err
	}
	cached := memory.NewMemCacheClient(client)
	g.discovery = cached
	return cached, nil
}

func (g *helmRESTClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	client, err := g.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}
	return restmapper.NewDeferredDiscoveryRESTMapper(client), nil
}

func (g *helmRESTClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return &helmClientConfig{getter: g}
}

type helmClientConfig struct {
	getter *helmRESTClientGetter
}

func (c *helmClientConfig) RawConfig() (clientcmdapi.Config, error) {
	return *clientcmdapi.NewConfig(), nil
}

func (c *helmClientConfig) ClientConfig() (*rest.Config, error) {
	return c.getter.ToRESTConfig()
}

func (c *helmClientConfig) Namespace() (string, bool, error) {
	namespace := strings.TrimSpace(c.getter.namespace)
	if namespace == "" {
		namespace = "default"
	}
	return namespace, true, nil
}

func (c *helmClientConfig) ConfigAccess() clientcmd.ConfigAccess {
	return clientcmd.NewDefaultClientConfigLoadingRules()
}

var _ genericclioptions.RESTClientGetter = &helmRESTClientGetter{}

func newHelmConfiguration(ctx context.Context, cluster, namespace string) (*action.Configuration, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	getter := &helmRESTClientGetter{config: clients.RestConfig, namespace: namespace}
	cfg := new(action.Configuration)
	debugLog := func(format string, args ...interface{}) {
		logger.Printf("[helm] "+format, args...)
	}
	if err := cfg.Init(getter, namespace, "secrets", debugLog); err != nil {
		return nil, fmt.Errorf("初始化 Helm 配置失败: %w", err)
	}
	return cfg, nil
}

func helmValuesFromBody(body map[string]any) (map[string]any, bool, error) {
	raw, exists := body["values"]
	if !exists || raw == nil {
		return map[string]any{}, false, nil
	}
	switch value := raw.(type) {
	case string:
		if strings.TrimSpace(value) == "" {
			return map[string]any{}, true, nil
		}
		values, err := chartutil.ReadValues([]byte(value))
		if err != nil {
			return nil, true, fmt.Errorf("Helm values YAML 无效: %w", err)
		}
		return map[string]any(values), true, nil
	case map[string]any:
		return value, true, nil
	default:
		return nil, true, fmt.Errorf("Helm values 必须是 YAML 字符串或 JSON 对象")
	}
}

func loadChartFromSource(ctx context.Context, source string, body map[string]any) (*chart.Chart, string, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, "", fmt.Errorf("缺少 Helm chart 来源")
	}
	if strings.HasPrefix(source, "oci://") {
		cfg := catalogRepoConfig{Type: "oci", URL: source}
		return pullOCIChart(ctx, cfg, source)
	}
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		cfg := catalogRepoConfig{Type: "helm", URL: source}
		return downloadChartHTTP(ctx, cfg, source)
	}
	if strings.HasPrefix(source, "file://") || strings.HasPrefix(source, "/") {
		if !allowLocalHelmChart() {
			return nil, "", fmt.Errorf("本地 Helm chart 路径未启用（需 HELM_ALLOW_LOCAL=1）")
		}
		localPath := source
		if strings.HasPrefix(localPath, "file://") {
			u, err := url.Parse(localPath)
			if err != nil {
				return nil, "", err
			}
			localPath = u.Path
		}
		loaded, err := loader.Load(localPath)
		if err != nil {
			return nil, "", fmt.Errorf("加载本地 Helm chart 失败: %w", err)
		}
		return loaded, localPath, nil
	}
	_ = body
	return nil, "", fmt.Errorf("不支持的 Helm chart 来源: %s", source)
}

func allowLocalHelmChart() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("HELM_ALLOW_LOCAL"))) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func resolveHelmChartSource(ctx context.Context, body map[string]any) (*chart.Chart, string, string, string, error) {
	version := strings.TrimSpace(mapString(body, "version", ""))
	chartRef := strings.TrimSpace(mapString(body, "chart", ""))
	repoName := strings.TrimSpace(mapString(body, "repo", ""))
	explicitURL := strings.TrimSpace(mapString(body, "chartUrl", mapString(body, "chartSource", "")))
	chartName := strings.TrimSpace(mapString(body, "chartName", ""))
	source := explicitURL
	repoLabel := repoName
	var loaded *chart.Chart
	var resolvedSource string
	var err error
	if source != "" {
		loaded, resolvedSource, err = loadChartFromSource(ctx, source, body)
	} else {
		if chartName == "" {
			chartName = chartRef
		}
		if repoName == "" {
			return nil, "", "", "", fmt.Errorf("缺少 chart 来源：请选择 Catalog 仓库或提供 chartUrl")
		}
		repo, loadErr := loadCatalogRepoByName(ctx, repoName)
		if loadErr != nil {
			return nil, "", "", "", loadErr
		}
		if !catalogRepoEnabled(repo) {
			return nil, "", "", "", fmt.Errorf("Catalog 仓库已停用: %s", repoName)
		}
		if mapString(repo, "status", "") != "Active" {
			charts, _ := repo["charts"].([]any)
			if len(charts) == 0 {
				return nil, "", "", "", fmt.Errorf("Catalog 仓库 %s 尚未成功刷新，请先执行刷新", repoName)
			}
		}
		entry, findErr := findCatalogChartEntry(repo, chartName, version)
		if findErr != nil {
			return nil, "", "", "", findErr
		}
		loaded, resolvedSource, err = loadChartForCatalogEntry(ctx, repo, entry)
		if version == "" {
			version = mapString(entry, "version", "")
		}
	}
	if err != nil {
		return nil, "", "", "", err
	}
	if loaded == nil || loaded.Metadata == nil {
		return nil, "", "", "", fmt.Errorf("Helm chart 元数据不可用")
	}
	chartName = loaded.Name()
	chartVersion := loaded.Metadata.Version
	if repoLabel == "" {
		repoLabel = "-"
	}
	body["repo"] = repoLabel
	body["chart"] = chartName
	body["version"] = chartVersion
	body["chartSource"] = resolvedSource
	return loaded, repoLabel, chartName, chartVersion, nil
}

func helmReleaseSummary(rel *release.Release, repo string) map[string]any {
	if rel == nil {
		return map[string]any{}
	}
	updated := rel.Info.LastDeployed.Time
	if updated.IsZero() {
		updated = rel.Info.FirstDeployed.Time
	}
	return map[string]any{
		"name":        rel.Name,
		"namespace":   rel.Namespace,
		"chart":       rel.Chart.Metadata.Name,
		"repo":        repo,
		"version":     rel.Chart.Metadata.Version,
		"appVersion":  rel.Chart.Metadata.AppVersion,
		"status":      strings.ToLower(string(rel.Info.Status)),
		"revision":    rel.Version,
		"updated":     updated.Local().Format("2006-01-02 15:04:05"),
		"description": rel.Info.Description,
	}
}
