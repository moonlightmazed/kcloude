package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextensionsclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/dynamic"

	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
)

const (
	uninstallSettleWait   = 90 * time.Second
	crdDeleteWait         = 90 * time.Second
	uninstallPollInterval = 2 * time.Second
)

// operatorFinalizerKinds 是由 operator 在运行期加 finalizer 的自定义资源类型。
// 主 chart 卸载后 operator 可能先于这些对象退出，它们会停在 Terminating，需要平台收尾。
var operatorFinalizerKinds = map[string]bool{
	"Prometheus": true, "Alertmanager": true, "ThanosRuler": true, "PrometheusAgent": true,
	"Logging": true,
}

var gvrPrometheuses = schema.GroupVersionResource{Group: monitoringCoreGroup, Version: "v1", Resource: "prometheuses"}

var (
	crdKindPattern = regexp.MustCompile(`(?im)^\s*kind:\s*["']?CustomResourceDefinition["']?\s*$`)
	crdNamePattern = regexp.MustCompile(`(?m)^\s{2}name:\s*["']?([A-Za-z0-9][A-Za-z0-9.\-]*)["']?\s*$`)
)

// uninstallObservabilityComponent 与 Rancher 的应用卸载保持一致：只卸载主 chart 的
// Helm release，保留系统命名空间、CRD chart release，以及用户创建的告警规则、
// 日志流水线等自定义资源。需要彻底清理 CRD 时由 removeObservabilityCRDs 显式处理。
func uninstallObservabilityComponent(ctx context.Context, cluster, component string) error {
	specs, err := observabilityChartSpecs(component)
	if err != nil {
		return err
	}
	main := specs[len(specs)-1]
	cfg, err := newStackHelmConfiguration(ctx, cluster, main.Namespace)
	if err != nil {
		return err
	}
	owned, err := releaseCustomResources(cfg, main.Name)
	if err != nil && !isHelmReleaseNotFound(err) {
		return fmt.Errorf("读取 chart %s 历史失败: %w", main.Name, err)
	}
	uninstall := action.NewUninstall(cfg)
	// 不用 Helm 的 Wait：release 内由 operator 加 finalizer 的资源可能卡住，
	// 由下面的收尾逻辑用更短的等待并精确处理，避免整次卸载超时失败。
	uninstall.Wait = false
	uninstall.IgnoreNotFound = true
	uninstall.Description = "Uninstalled by Kcloude Observability"
	if _, err := uninstall.Run(main.Name); err != nil {
		return fmt.Errorf("卸载 chart %s 失败: %w", main.Name, err)
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := settleReleaseCustomResources(ctx, clients, owned); err != nil {
		return err
	}
	return removeKcloudeManagedObjects(ctx, clients, component)
}

type releaseCustomResource struct {
	GVR       schema.GroupVersionResource
	Namespace string
	Name      string
}

// releaseCustomResources 从主 chart 最近一次 release 的清单中取出带 operator finalizer 的自定义资源。
func releaseCustomResources(cfg *action.Configuration, releaseName string) ([]releaseCustomResource, error) {
	rel, err := cfg.Releases.Last(releaseName)
	if err != nil {
		return nil, err
	}
	return customResourcesFromManifest(rel.Manifest), nil
}

func customResourcesFromManifest(manifest string) []releaseCustomResource {
	out := make([]releaseCustomResource, 0, 4)
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), 4096)
	for {
		document := map[string]any{}
		if err := decoder.Decode(&document); err != nil {
			if err == io.EOF {
				break
			}
			continue
		}
		kind := strings.TrimSpace(fmt.Sprint(document["kind"]))
		if !operatorFinalizerKinds[kind] {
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
		// 与 Kubernetes 的资源复数规则一致：以 s 结尾的 kind 加 es（Prometheus → prometheuses）。
		plural := strings.ToLower(kind) + "s"
		if strings.HasSuffix(kind, "s") {
			plural = strings.ToLower(kind) + "es"
		}
		out = append(out, releaseCustomResource{
			GVR:       gv.WithResource(plural),
			Namespace: strings.TrimSpace(fmt.Sprint(metadata["namespace"])),
			Name:      name,
		})
	}
	return out
}

func existingCustomResources(ctx context.Context, clients *kubeclient.Clients, items []releaseCustomResource) ([]releaseCustomResource, error) {
	if clients == nil || clients.Dynamic == nil {
		return nil, fmt.Errorf("Kubernetes dynamic 客户端不可用")
	}
	pending := make([]releaseCustomResource, 0, len(items))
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

// settleReleaseCustomResources 等待 release 内的自定义资源删除完成；operator 已先退出时，
// 只对这些属于本次 release 的对象移除 finalizer。
func settleReleaseCustomResources(ctx context.Context, clients *kubeclient.Clients, owned []releaseCustomResource) error {
	if len(owned) == 0 {
		return nil
	}
	pending := owned
	deadline := time.Now().Add(uninstallSettleWait)
	for len(pending) > 0 && time.Now().Before(deadline) {
		if err := sleepObservability(ctx, uninstallPollInterval); err != nil {
			return err
		}
		var err error
		if pending, err = existingCustomResources(ctx, clients, pending); err != nil {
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
	deadline = time.Now().Add(uninstallSettleWait)
	for len(pending) > 0 && time.Now().Before(deadline) {
		if err := sleepObservability(ctx, uninstallPollInterval); err != nil {
			return err
		}
		var err error
		if pending, err = existingCustomResources(ctx, clients, pending); err != nil {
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

// removeKcloudeManagedObjects 清理 Kcloude 随组件创建的辅助对象。
// 只删除带 kcloude.io/managed=true 标签的对象，避免误删用户创建的同名资源。
func removeKcloudeManagedObjects(ctx context.Context, clients *kubeclient.Clients, component string) error {
	if clients == nil || clients.Kube == nil {
		return fmt.Errorf("Kubernetes 客户端不可用")
	}
	switch component {
	case "monitoring":
		role, err := clients.Kube.RbacV1().ClusterRoles().Get(ctx, monitoringUIAccessRoleName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if role.Labels[monitoringManagedLabel] != "true" {
			return nil
		}
		return clients.Kube.RbacV1().ClusterRoles().Delete(ctx, role.Name, metav1.DeleteOptions{})
	case "logging":
		targets := []struct {
			gvr  schema.GroupVersionResource
			name string
		}{
			{gvrLoggingClusterOutputs, loggingDefaultOutputName},
			{gvrLoggingClusterFlows, loggingDefaultFlowName},
		}
		for _, target := range targets {
			resource := clients.Dynamic.Resource(target.gvr).Namespace(loggingNamespace)
			existing, err := resource.Get(ctx, target.name, metav1.GetOptions{})
			if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
				continue
			}
			if err != nil {
				return err
			}
			if existing.GetLabels()[monitoringManagedLabel] != "true" {
				continue
			}
			if err := resource.Delete(ctx, target.name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("删除 %s %s 失败: %w", target.gvr.Resource, target.name, err)
			}
		}
	}
	return nil
}

// removeObservabilityCRDs 是显式的破坏性操作：卸载 CRD chart release，并只删除该 chart
// 清单内的 CRD。CRD 被删除时，集群内对应类型的自定义资源会一并删除。
func removeObservabilityCRDs(ctx context.Context, cluster, component string) error {
	specs, err := observabilityChartSpecs(component)
	if err != nil {
		return err
	}
	crdChart, main := specs[0], specs[len(specs)-1]
	if crdChart.Name == main.Name {
		return fmt.Errorf("%s 没有独立的 CRD chart，无需删除 CRD", component)
	}
	cfg, err := newStackHelmConfiguration(ctx, cluster, crdChart.Namespace)
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if _, status, versionErr := helmReleaseVersion(ctx, clients.Kube, main.Namespace, main.Name); versionErr == nil {
		return fmt.Errorf("%s 主组件仍处于安装状态（%s），请先卸载主组件再删除 CRD", component, status)
	}
	history, err := action.NewHistory(cfg).Run(crdChart.Name)
	if err != nil && !isHelmReleaseNotFound(err) {
		return fmt.Errorf("读取 chart %s 历史失败: %w", crdChart.Name, err)
	}
	if len(history) == 0 {
		return fmt.Errorf("%s 的 CRD chart 未安装", component)
	}
	// 先取得 CRD 清单再执行删除；下载失败时不动集群里的任何东西。
	loaded, err := downloadObservabilityChart(ctx, crdChart)
	if err != nil {
		return err
	}
	names, err := crdNamesFromChart(loaded)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("chart %s 中未找到 CRD 清单，已中止删除", crdChart.Name)
	}
	uninstall := action.NewUninstall(cfg)
	uninstall.Wait = true
	uninstall.Timeout = monitoringStackTimeout
	uninstall.Description = "CRDs removed by Kcloude Observability"
	if _, err := uninstall.Run(crdChart.Name); err != nil {
		return fmt.Errorf("卸载 chart %s 失败: %w", crdChart.Name, err)
	}
	return deleteCustomResourceDefinitions(ctx, clients, names)
}

// crdNamesFromChart 收集 chart 中的 CRD 名称，覆盖三种存放方式：
// crds/ 目录、templates/ 中的 CRD 模板、files/ 中的 tgz 压缩包（Rancher 的 monitoring CRD chart）。
func crdNamesFromChart(loaded *chart.Chart) ([]string, error) {
	names := map[string]bool{}
	collect := func(raw []byte) {
		for _, document := range strings.Split(string(raw), "\n---") {
			if !crdKindPattern.MatchString(document) {
				continue
			}
			if match := crdNamePattern.FindStringSubmatch(document); match != nil {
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
		if err := collectTarGzip(file.Data, collect); err != nil {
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

func collectTarGzip(raw []byte, collect func([]byte)) error {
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

func deleteCustomResourceDefinitions(ctx context.Context, clients *kubeclient.Clients, names []string) error {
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
		if err := waitCustomResourceDefinitionGone(ctx, clients, apiExtensions, definition); err != nil {
			stuck = append(stuck, name)
			logger.Printf("[observability] CRD %s 未能在限时内删除: %v", name, err)
		}
	}
	if len(stuck) > 0 {
		return fmt.Errorf("以下 CRD 仍在删除中，可稍后重试: %s", strings.Join(stuck, ", "))
	}
	return nil
}

func waitCustomResourceDefinitionGone(ctx context.Context, clients *kubeclient.Clients, apiExtensions apiextensionsclient.Interface, definition *apiextensionsv1.CustomResourceDefinition) error {
	deadline := time.Now().Add(crdDeleteWait)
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
			if err := clearCustomResourceFinalizers(ctx, clients, definition); err != nil {
				return err
			}
			cleaned = true
			deadline = time.Now().Add(crdDeleteWait)
		}
		if err := sleepObservability(ctx, uninstallPollInterval); err != nil {
			return err
		}
	}
}

// clearCustomResourceFinalizers 在 CRD 因残留的自定义资源而无法删除时，
// 只处理该 CRD 下已在删除中的自定义资源。
func clearCustomResourceFinalizers(ctx context.Context, clients *kubeclient.Clients, definition *apiextensionsv1.CustomResourceDefinition) error {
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

func sleepObservability(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
