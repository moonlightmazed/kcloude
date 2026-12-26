package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	apiextensionsclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	memory "k8s.io/client-go/discovery/cached/memory"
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

func ensureObservabilityChart(ctx context.Context, cluster string, spec chartSpec, loaded *chart.Chart, values map[string]any) error {
	cfg, err := newStackHelmConfiguration(ctx, cluster, spec.Namespace)
	if err != nil {
		return err
	}
	history, err := action.NewHistory(cfg).Run(spec.Name)
	if err != nil && !isHelmReleaseNotFound(err) {
		return fmt.Errorf("读取 chart %s 历史失败: %w", spec.Name, err)
	}
	if len(history) == 0 {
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

func installObservabilityComponent(ctx context.Context, cluster, component, version string) error {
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
		var values map[string]any
		switch spec.Name {
		case "rancher-monitoring":
			values = monitoringChartValues()
		case "rancher-logging":
			values = loggingChartValues()
		}
		if err := ensureObservabilityChart(ctx, cluster, spec, loaded, values); err != nil {
			return err
		}
	}
	return nil
}

func uninstallObservabilityComponent(ctx context.Context, cluster, component string) error {
	specs, err := observabilityChartSpecs(component)
	if err != nil {
		return err
	}
	if len(specs) == 0 {
		return fmt.Errorf("组件 %s 没有可卸载的 chart", component)
	}
	namespace := specs[0].Namespace
	cfg, err := newStackHelmConfiguration(ctx, cluster, namespace)
	if err != nil {
		return err
	}
	// specs 顺序为 CRD、主 chart；卸载必须先主 chart 后 CRD。
	for i := len(specs) - 1; i >= 0; i-- {
		spec := specs[i]
		if strings.HasSuffix(spec.Name, "-crd") {
			if err := prepareObservabilityCRDUninstall(ctx, cluster, component); err != nil {
				return err
			}
		}
		uninstall := action.NewUninstall(cfg)
		uninstall.Wait = true
		uninstall.Timeout = monitoringStackTimeout
		uninstall.IgnoreNotFound = true
		uninstall.Description = "Uninstalled by Kcloude Observability"
		if _, err := uninstall.Run(spec.Name); err != nil {
			return fmt.Errorf("卸载 chart %s 失败: %w", spec.Name, err)
		}
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if _, err := clients.Kube.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{}); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if err := ensureObservabilityNamespaceEmpty(ctx, clients, namespace); err != nil {
		return err
	}
	if err := clients.Kube.CoreV1().Namespaces().Delete(ctx, namespace, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除可观测性系统 Namespace %s 失败: %w", namespace, err)
	}
	return nil
}

func ensureObservabilityNamespaceEmpty(ctx context.Context, clients *kubeclient.Clients, namespace string) error {
	pods, err := clients.Kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if pods != nil && len(pods.Items) > 0 {
		return fmt.Errorf("组件已卸载，但 Namespace %s 仍有 %d 个 Pod，未自动删除命名空间", namespace, len(pods.Items))
	}
	claims, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).List(ctx, metav1.ListOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if claims != nil && len(claims.Items) > 0 {
		return fmt.Errorf("组件已卸载，但 Namespace %s 仍有 %d 个 PVC，未自动删除命名空间", namespace, len(claims.Items))
	}
	return nil
}

func prepareObservabilityCRDUninstall(ctx context.Context, cluster, component string) error {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	apiExtensions, err := apiextensionsclient.NewForConfig(clients.RestConfig)
	if err != nil {
		return fmt.Errorf("创建 CRD 客户端失败: %w", err)
	}
	groupSuffix := ".monitoring.coreos.com"
	if component == "logging" {
		groupSuffix = ".logging.banzaicloud.io"
	}
	list, err := apiExtensions.ApiextensionsV1().CustomResourceDefinitions().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("列出 CRD 失败: %w", err)
	}
	for i := range list.Items {
		crd := &list.Items[i]
		if !strings.HasSuffix(crd.Name, groupSuffix) {
			continue
		}
		remaining := removeCRDCleanupFinalizer(crd.Finalizers)
		if len(remaining) == len(crd.Finalizers) {
			continue
		}
		copy := crd.DeepCopy()
		copy.Finalizers = remaining
		if _, err := apiExtensions.ApiextensionsV1().CustomResourceDefinitions().Update(ctx, copy, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("清理 CRD %s finalizer 失败: %w", crd.Name, err)
		}
	}
	return nil
}

func removeCRDCleanupFinalizer(finalizers []string) []string {
	out := make([]string, 0, len(finalizers))
	for _, finalizer := range finalizers {
		if finalizer == "customresourcecleanup.apiextensions.k8s.io" {
			continue
		}
		out = append(out, finalizer)
	}
	return out
}
