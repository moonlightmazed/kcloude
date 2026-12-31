package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	memory "k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/netguard"
	"kcloude/kcloude-common/response"
)

type cisRESTClientGetter struct {
	config    *rest.Config
	namespace string
	discovery discovery.CachedDiscoveryInterface
}

func (g *cisRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	if g.config == nil {
		return nil, fmt.Errorf("Kubernetes REST 配置不可用")
	}
	copy := rest.CopyConfig(g.config)
	copy.Timeout = 0
	return copy, nil
}

func (g *cisRESTClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	if g.discovery != nil {
		return g.discovery, nil
	}
	restConfig, err := g.ToRESTConfig()
	if err != nil {
		return nil, err
	}
	client, err := discovery.NewDiscoveryClientForConfig(restConfig)
	if err != nil {
		return nil, err
	}
	g.discovery = memory.NewMemCacheClient(client)
	return g.discovery, nil
}

func (g *cisRESTClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	client, err := g.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}
	return restmapper.NewDeferredDiscoveryRESTMapper(client), nil
}

func (g *cisRESTClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return &cisClientConfig{getter: g}
}

type cisClientConfig struct{ getter *cisRESTClientGetter }

func (c *cisClientConfig) RawConfig() (clientcmdapi.Config, error) {
	return *clientcmdapi.NewConfig(), nil
}
func (c *cisClientConfig) ClientConfig() (*rest.Config, error) { return c.getter.ToRESTConfig() }
func (c *cisClientConfig) Namespace() (string, bool, error) {
	ns := strings.TrimSpace(c.getter.namespace)
	if ns == "" {
		ns = cisOperatorNS
	}
	return ns, true, nil
}
func (c *cisClientConfig) ConfigAccess() clientcmd.ConfigAccess {
	return clientcmd.NewDefaultClientConfigLoadingRules()
}

var _ genericclioptions.RESTClientGetter = &cisRESTClientGetter{}

func newCISHelmConfiguration(ctx context.Context, cluster, namespace string) (*action.Configuration, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	getter := &cisRESTClientGetter{config: clients.RestConfig, namespace: namespace}
	cfg := new(action.Configuration)
	if err := cfg.Init(getter, namespace, "secrets", func(format string, args ...interface{}) {
		logger.Printf("[ops-cis-helm] "+format, args...)
	}); err != nil {
		return nil, fmt.Errorf("初始化 Helm 配置失败: %w", err)
	}
	return cfg, nil
}

func cisChartBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(config.Get("CIS_CHART_BASE_URL", defaultCISChartBaseURL)), "/")
	if base == "" {
		base = defaultCISChartBaseURL
	}
	return base
}

func cisChartVersion() string {
	version := strings.TrimSpace(config.Get("CIS_CHART_VERSION", defaultCISChartVersion))
	if version == "" {
		version = defaultCISChartVersion
	}
	return version
}

func downloadCISChart(ctx context.Context, name, version string) (*chart.Chart, error) {
	url := fmt.Sprintf("%s/%s/%s-%s.tgz", cisChartBaseURL(), name, name, version)
	if _, err := netguard.ValidateURL(ctx, url); err != nil {
		return nil, fmt.Errorf("chart URL 被安全策略拒绝: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := netguard.SafeHTTPClient(60 * time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载 chart %s 失败: %w", name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("下载 chart %s 失败: HTTP %d", name, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	loaded, err := loader.LoadArchive(io.NopCloser(strings.NewReader(string(raw))))
	if err != nil {
		return nil, fmt.Errorf("解析 chart %s 失败: %w", name, err)
	}
	return loaded, nil
}

func cisChartValues(cluster string) map[string]any {
	return map[string]any{
		"alerts": map[string]any{"enabled": true},
		"global": map[string]any{"cattle": map[string]any{"clusterName": cluster}},
	}
}

func ensureCISChart(ctx context.Context, cluster, name, version string) error {
	loaded, err := downloadCISChart(ctx, name, version)
	if err != nil {
		return err
	}
	cfg, err := newCISHelmConfiguration(ctx, cluster, cisOperatorNS)
	if err != nil {
		return err
	}
	history, err := action.NewHistory(cfg).Run(name)
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "not found") {
		return fmt.Errorf("读取 chart %s 历史失败: %w", name, err)
	}
	if len(history) == 0 {
		install := action.NewInstall(cfg)
		install.ReleaseName = name
		install.Namespace = cisOperatorNS
		install.CreateNamespace = true
		install.Wait = true
		install.Timeout = 10 * time.Minute
		install.Description = "Installed by Kcloude CIS"
		if _, err := install.RunWithContext(ctx, loaded, cisChartValues(cluster)); err != nil {
			return fmt.Errorf("安装 chart %s 失败: %w", name, err)
		}
		return nil
	}
	upgrade := action.NewUpgrade(cfg)
	upgrade.Namespace = cisOperatorNS
	upgrade.Wait = true
	upgrade.Timeout = 10 * time.Minute
	upgrade.Description = "Upgraded by Kcloude CIS"
	if _, err := upgrade.RunWithContext(ctx, name, loaded, cisChartValues(cluster)); err != nil {
		return fmt.Errorf("升级 chart %s 失败: %w", name, err)
	}
	return nil
}

func installCISChart(ctx context.Context, cluster string) error {
	version := cisChartVersion()
	// CRD chart 可能不存在于本地镜像；存在则先安装，缺失时由主 chart 或预置 CRD 兜底。
	if err := ensureCISChart(ctx, cluster, "rancher-cis-benchmark-crd", version); err != nil {
		logger.Printf("[ops] 安装 CIS CRD chart 跳过: %v", err)
	}
	if err := ensureCISChart(ctx, cluster, "rancher-cis-benchmark", version); err != nil {
		return err
	}
	return nil
}

func cisInstallHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body := map[string]any{}
		if raw, err := c.Body(); err == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		cluster := strings.TrimSpace(crud.TextField(body, "cluster"))
		if cluster == "" {
			cluster = strings.TrimSpace(string(c.Query("cluster")))
		}
		if cluster == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 cluster")
			return
		}
		if err := installCISChart(ctx, cluster); err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		response.OK(c, map[string]any{"cluster": cluster, "installed": true, "version": cisChartVersion()})
	}
}
