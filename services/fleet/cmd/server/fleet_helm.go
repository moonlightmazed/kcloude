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
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextensionsclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	memory "k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/netguard"
)

type fleetRESTClientGetter struct {
	config    *rest.Config
	namespace string
	discovery discovery.CachedDiscoveryInterface
}

func (g *fleetRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	if g.config == nil {
		return nil, fmt.Errorf("Kubernetes REST 配置不可用")
	}
	copy := rest.CopyConfig(g.config)
	copy.Timeout = 0
	return copy, nil
}

func (g *fleetRESTClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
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

func (g *fleetRESTClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	client, err := g.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}
	return restmapper.NewDeferredDiscoveryRESTMapper(client), nil
}

func (g *fleetRESTClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return &fleetClientConfig{getter: g}
}

type fleetClientConfig struct {
	getter *fleetRESTClientGetter
}

func (c *fleetClientConfig) RawConfig() (clientcmdapi.Config, error) {
	return *clientcmdapi.NewConfig(), nil
}

func (c *fleetClientConfig) ClientConfig() (*rest.Config, error) {
	return c.getter.ToRESTConfig()
}

func (c *fleetClientConfig) Namespace() (string, bool, error) {
	namespace := strings.TrimSpace(c.getter.namespace)
	if namespace == "" {
		namespace = fleetSystemNamespace
	}
	return namespace, true, nil
}

func (c *fleetClientConfig) ConfigAccess() clientcmd.ConfigAccess {
	return clientcmd.NewDefaultClientConfigLoadingRules()
}

var _ genericclioptions.RESTClientGetter = &fleetRESTClientGetter{}

func newFleetHelmConfiguration(ctx context.Context, cluster, namespace string) (*action.Configuration, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	getter := &fleetRESTClientGetter{config: clients.RestConfig, namespace: namespace}
	cfg := new(action.Configuration)
	if err := cfg.Init(getter, namespace, "secrets", func(format string, args ...interface{}) {
		logger.Printf("[fleet-helm] "+format, args...)
	}); err != nil {
		return nil, fmt.Errorf("初始化 Fleet Helm 配置失败: %w", err)
	}
	return cfg, nil
}

func downloadFleetChart(ctx context.Context, spec fleetChartSpec) (*chart.Chart, error) {
	if _, err := netguard.ValidateURL(ctx, spec.URL); err != nil {
		return nil, fmt.Errorf("Fleet chart URL 被安全策略拒绝: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := netguard.SafeHTTPClient(60 * time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载 Fleet chart %s 失败: %w", spec.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("下载 Fleet chart %s 失败: HTTP %d", spec.Name, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	loaded, err := loader.LoadArchive(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("解析 Fleet chart %s 失败: %w", spec.Name, err)
	}
	return loaded, nil
}

func ensureFleetChart(ctx context.Context, cluster string, spec fleetChartSpec, loaded *chart.Chart, values map[string]any) error {
	cfg, err := newFleetHelmConfiguration(ctx, cluster, fleetSystemNamespace)
	if err != nil {
		return err
	}
	history, err := action.NewHistory(cfg).Run(spec.Name)
	if err != nil && !isFleetReleaseNotFound(err) {
		return fmt.Errorf("读取 Fleet chart 历史 %s 失败: %w", spec.Name, err)
	}
	timeout := 5 * time.Minute
	if len(history) == 0 {
		install := action.NewInstall(cfg)
		install.ReleaseName = spec.Name
		install.Namespace = fleetSystemNamespace
		install.CreateNamespace = true
		install.Wait = true
		install.Timeout = timeout
		install.Description = "Installed by Kcloude Fleet"
		if _, err := install.RunWithContext(ctx, loaded, values); err != nil {
			return fmt.Errorf("安装 Fleet chart %s 失败: %w", spec.Name, err)
		}
		return nil
	}
	upgrade := action.NewUpgrade(cfg)
	upgrade.Namespace = fleetSystemNamespace
	upgrade.Wait = true
	upgrade.Timeout = timeout
	upgrade.ResetValues = true
	upgrade.MaxHistory = 5
	upgrade.Description = "Upgraded by Kcloude Fleet"
	if _, err := upgrade.RunWithContext(ctx, spec.Name, loaded, values); err != nil {
		return fmt.Errorf("升级 Fleet chart %s 失败: %w", spec.Name, err)
	}
	return nil
}

func isFleetReleaseNotFound(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "release: not found")
}

func installFleetCharts(ctx context.Context, cluster, version string) error {
	if strings.TrimSpace(version) != "" && version != fleetChartVersion {
		return fmt.Errorf("不支持的 Fleet chart 版本 %s", version)
	}
	for _, spec := range fleetChartSpecs() {
		loaded, err := downloadFleetChart(ctx, spec)
		if err != nil {
			return err
		}
		var values map[string]any
		if spec.Name == "fleet" {
			values, err = fleetChartValuesForCluster(ctx, cluster)
			if err != nil {
				return err
			}
		}
		if err := ensureFleetChart(ctx, cluster, spec, loaded, values); err != nil {
			return err
		}
	}
	return nil
}

func uninstallFleetCharts(ctx context.Context, cluster string) error {
	cfg, err := newFleetHelmConfiguration(ctx, cluster, fleetSystemNamespace)
	if err != nil {
		return err
	}
	for _, name := range []string{"fleet"} {
		uninstall := action.NewUninstall(cfg)
		uninstall.Wait = true
		uninstall.Timeout = 5 * time.Minute
		uninstall.IgnoreNotFound = true
		if _, err := uninstall.Run(name); err != nil {
			return fmt.Errorf("卸载 Fleet chart %s 失败: %w", name, err)
		}
	}
	if err := prepareFleetCRDUninstall(ctx, cluster); err != nil {
		return err
	}
	if err := cleanupFleetCustomResources(ctx, cluster); err != nil {
		return err
	}
	uninstallCRD := action.NewUninstall(cfg)
	uninstallCRD.Wait = true
	uninstallCRD.Timeout = 5 * time.Minute
	uninstallCRD.IgnoreNotFound = true
	if _, err := uninstallCRD.Run("fleet-crd"); err != nil {
		return fmt.Errorf("卸载 Fleet chart fleet-crd 失败: %w", err)
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	for _, namespace := range []string{fleetLocalAgentNamespace, fleetSystemNamespace} {
		if err := clients.Kube.CoreV1().Namespaces().Delete(ctx, namespace, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("清理 Fleet 系统 Namespace %s 失败: %w", namespace, err)
		}
	}
	return nil
}

func cleanupFleetCustomResources(ctx context.Context, cluster string) error {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	apiExtensions, err := apiextensionsclient.NewForConfig(clients.RestConfig)
	if err != nil {
		return fmt.Errorf("创建 CRD 客户端失败: %w", err)
	}
	list, err := apiExtensions.ApiextensionsV1().CustomResourceDefinitions().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("列出 Fleet CRD 失败: %w", err)
	}
	for i := range list.Items {
		crd := &list.Items[i]
		if !strings.HasSuffix(crd.Name, "."+fleetGroup) {
			continue
		}
		gvr := schema.GroupVersionResource{Group: fleetGroup, Version: fleetAPIVersion, Resource: crd.Spec.Names.Plural}
		resource := clients.Dynamic.Resource(gvr)
		var items []map[string]any
		if crd.Spec.Scope == apiextensionsv1.NamespaceScoped {
			objects, listErr := resource.Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
			if listErr != nil {
				if apierrors.IsNotFound(listErr) {
					continue
				}
				return fmt.Errorf("列出 Fleet 资源 %s 失败: %w", crd.Spec.Names.Plural, listErr)
			}
			for j := range objects.Items {
				items = append(items, map[string]any{"namespace": objects.Items[j].GetNamespace(), "name": objects.Items[j].GetName()})
			}
		} else {
			objects, listErr := resource.List(ctx, metav1.ListOptions{})
			if listErr != nil {
				if apierrors.IsNotFound(listErr) {
					continue
				}
				return fmt.Errorf("列出 Fleet 资源 %s 失败: %w", crd.Spec.Names.Plural, listErr)
			}
			for j := range objects.Items {
				items = append(items, map[string]any{"namespace": "", "name": objects.Items[j].GetName()})
			}
		}
		for _, item := range items {
			namespace := mapString(item, "namespace", "")
			name := mapString(item, "name", "")
			if name == "" {
				continue
			}
			var target dynamic.ResourceInterface = resource
			if namespace != "" {
				target = resource.Namespace(namespace)
			}
			if _, patchErr := target.Patch(ctx, name, types.MergePatchType, []byte(`{"metadata":{"finalizers":null}}`), metav1.PatchOptions{}); patchErr != nil && !apierrors.IsNotFound(patchErr) {
				return fmt.Errorf("清理 Fleet 资源 %s/%s finalizer 失败: %w", namespace, name, patchErr)
			}
			if deleteErr := target.Delete(ctx, name, metav1.DeleteOptions{}); deleteErr != nil && !apierrors.IsNotFound(deleteErr) {
				return fmt.Errorf("删除 Fleet 资源 %s/%s 失败: %w", namespace, name, deleteErr)
			}
		}
	}
	return nil
}

func removeFleetCRDCleanupFinalizer(finalizers []string) []string {
	out := make([]string, 0, len(finalizers))
	for _, finalizer := range finalizers {
		if finalizer == "customresourcecleanup.apiextensions.k8s.io" {
			continue
		}
		out = append(out, finalizer)
	}
	return out
}

func prepareFleetCRDUninstall(ctx context.Context, cluster string) error {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	apiExtensions, err := apiextensionsclient.NewForConfig(clients.RestConfig)
	if err != nil {
		return fmt.Errorf("创建 CRD 客户端失败: %w", err)
	}
	list, err := apiExtensions.ApiextensionsV1().CustomResourceDefinitions().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("列出 Fleet CRD 失败: %w", err)
	}
	for i := range list.Items {
		crd := &list.Items[i]
		if !strings.HasSuffix(crd.Name, "."+fleetGroup) {
			continue
		}
		remaining := removeFleetCRDCleanupFinalizer(crd.Finalizers)
		if len(remaining) == len(crd.Finalizers) {
			continue
		}
		copy := crd.DeepCopy()
		copy.Finalizers = remaining
		if _, err := apiExtensions.ApiextensionsV1().CustomResourceDefinitions().Update(ctx, copy, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("清理 Fleet CRD %s finalizer 失败: %w", crd.Name, err)
		}
	}
	return nil
}
