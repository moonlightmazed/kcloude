package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	memory "k8s.io/client-go/discovery/cached/memory"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/netguard"
)

type stackRESTClientGetter struct {
	config    *rest.Config
	namespace string
	discovery discovery.CachedDiscoveryInterface
}

func (g *stackRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	if g.config == nil {
		return nil, fmt.Errorf("Kubernetes REST 配置不可用")
	}
	copy := rest.CopyConfig(g.config)
	copy.Timeout = 0
	return copy, nil
}

func (g *stackRESTClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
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

func (g *stackRESTClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	client, err := g.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}
	return restmapper.NewDeferredDiscoveryRESTMapper(client), nil
}

func (g *stackRESTClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return &stackClientConfig{getter: g}
}

type stackClientConfig struct {
	getter *stackRESTClientGetter
}

func (c *stackClientConfig) RawConfig() (clientcmdapi.Config, error) {
	return *clientcmdapi.NewConfig(), nil
}

func (c *stackClientConfig) ClientConfig() (*rest.Config, error) {
	return c.getter.ToRESTConfig()
}

func (c *stackClientConfig) Namespace() (string, bool, error) {
	namespace := strings.TrimSpace(c.getter.namespace)
	if namespace == "" {
		namespace = monitoringNamespace
	}
	return namespace, true, nil
}

func (c *stackClientConfig) ConfigAccess() clientcmd.ConfigAccess {
	return clientcmd.NewDefaultClientConfigLoadingRules()
}

var _ genericclioptions.RESTClientGetter = &stackRESTClientGetter{}

func newStackHelmConfiguration(ctx context.Context, cluster, namespace string) (*action.Configuration, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	getter := &stackRESTClientGetter{config: clients.RestConfig, namespace: namespace}
	cfg := new(action.Configuration)
	if err := cfg.Init(getter, namespace, "secrets", func(format string, args ...interface{}) {
		logger.Printf("[observability-helm] "+format, args...)
	}); err != nil {
		return nil, fmt.Errorf("初始化 Helm 配置失败: %w", err)
	}
	return cfg, nil
}

func downloadObservabilityChart(ctx context.Context, spec chartSpec) (*chart.Chart, error) {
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

// systemProjectIDLabel 与项目默认 NetworkPolicy（np-default）放行的 System 项目标签一致。
const systemProjectIDLabel = "field.cattle.io/projectId"

// ensureStackNamespace 保证组件命名空间存在且归属 System 项目。
// kcloude 为每个项目命名空间生成默认 NetworkPolicy，只放行同项目与 System 项目的流量；
// Prometheus 抓取、Alertmanager 通知都从组件命名空间进入业务命名空间，不归入 System 项目就会被隔离挡住
// （Rancher 对项目网络隔离的处理方式同样是把监控命名空间移入 System 项目）。
// 已归属其他项目的命名空间保持原样。
func ensureStackNamespace(ctx context.Context, cluster, namespace string) error {
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	return ensureSystemProjectNamespace(ctx, clients.Kube.CoreV1().Namespaces(), namespace)
}

func ensureSystemProjectNamespace(ctx context.Context, namespaces typedcorev1.NamespaceInterface, namespace string) error {
	existing, err := namespaces.Get(ctx, namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err := namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   namespace,
			Labels: map[string]string{"name": namespace, systemProjectIDLabel: "system"},
		}}, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	if existing.Labels[systemProjectIDLabel] != "" {
		return nil
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"labels": map[string]string{systemProjectIDLabel: "system"}}})
	if err != nil {
		return err
	}
	_, err = namespaces.Patch(ctx, namespace, types.MergePatchType, patch, metav1.PatchOptions{})
	return err
}

// ensureObservabilityChart 安装或升级单个 chart。overrides 是用户覆盖值（点路径键）；
// 升级时先继承已有 release 里的覆盖值，再应用本次传入的值。
func ensureObservabilityChart(ctx context.Context, cluster string, spec chartSpec, loaded *chart.Chart, overrides map[string]any) error {
	if err := ensureStackNamespace(ctx, cluster, spec.Namespace); err != nil {
		return fmt.Errorf("准备 chart %s 命名空间 %s 失败: %w", spec.Name, spec.Namespace, err)
	}
	cfg, err := newStackHelmConfiguration(ctx, cluster, spec.Namespace)
	if err != nil {
		return err
	}
	history, err := action.NewHistory(cfg).Run(spec.Name)
	if err != nil && !isHelmReleaseNotFound(err) {
		return fmt.Errorf("读取 chart %s 历史失败: %w", spec.Name, err)
	}
	if len(history) == 0 {
		values, err := stackValuesFor(spec.Name, cluster, overrides)
		if err != nil {
			return err
		}
		install := action.NewInstall(cfg)
		install.ReleaseName = spec.Name
		install.Namespace = spec.Namespace
		install.CreateNamespace = true
		install.Wait = true
		install.Timeout = monitoringStackTimeout
		install.Description = "Installed by Kcloude Observability"
		if _, err := install.RunWithContext(ctx, loaded, values); err != nil {
			return fmt.Errorf("安装 chart %s 失败: %w", spec.Name, err)
		}
		return nil
	}
	values, err := stackValuesFor(spec.Name, cluster, mergeStackOverrides(stackOverridesFromRelease(history[0]), overrides))
	if err != nil {
		return err
	}
	upgrade := action.NewUpgrade(cfg)
	upgrade.Namespace = spec.Namespace
	upgrade.Wait = true
	upgrade.Timeout = monitoringStackTimeout
	upgrade.ResetValues = true
	upgrade.MaxHistory = 5
	upgrade.Description = "Upgraded by Kcloude Observability"
	if _, err := upgrade.RunWithContext(ctx, spec.Name, loaded, values); err != nil {
		return fmt.Errorf("升级 chart %s 失败: %w", spec.Name, err)
	}
	return nil
}

func isHelmReleaseNotFound(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "release: not found")
}

// installObservabilityComponent 安装或升级组件的全部 chart（CRD chart 在前，主 chart 在后）。
func installObservabilityComponent(ctx context.Context, cluster, component, version string, overrides map[string]any) error {
	specs, err := observabilityChartSpecs(component)
	if err != nil {
		return err
	}
	version = strings.TrimSpace(version)
	for _, spec := range specs {
		if version != "" && version != spec.Version {
			return fmt.Errorf("%s 仅支持 Rancher v2.11 对齐版本 %s", component, spec.Version)
		}
	}
	for _, spec := range specs {
		loaded, err := downloadObservabilityChart(ctx, spec)
		if err != nil {
			return err
		}
		if err := ensureObservabilityChart(ctx, cluster, spec, loaded, overrides); err != nil {
			return err
		}
	}
	return nil
}

// configureObservabilityComponent 更新组件主 chart 的用户覆盖值（例如集群级默认通知），
// 以 Helm upgrade 生效，组件必须已经安装。
func configureObservabilityComponent(ctx context.Context, cluster, component string, overrides map[string]any) error {
	specs, err := observabilityChartSpecs(component)
	if err != nil {
		return err
	}
	main := specs[len(specs)-1]
	if err := sanitizeStackOverrides(main.Name, overrides); err != nil {
		return err
	}
	cfg, err := newStackHelmConfiguration(ctx, cluster, main.Namespace)
	if err != nil {
		return err
	}
	history, err := action.NewHistory(cfg).Run(main.Name)
	if err != nil && !isHelmReleaseNotFound(err) {
		return fmt.Errorf("读取 chart %s 历史失败: %w", main.Name, err)
	}
	if len(history) == 0 {
		return fmt.Errorf("%s 组件未安装，请先安装再修改配置", component)
	}
	loaded, err := downloadObservabilityChart(ctx, main)
	if err != nil {
		return err
	}
	return ensureObservabilityChart(ctx, cluster, main, loaded, overrides)
}
