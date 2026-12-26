package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/release"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

func helmReleaseHistory(ctx context.Context, cluster, namespace, name string) ([]*kubeclient.HelmRelease, error) {
	if name == "" {
		return nil, fmt.Errorf("缺少 Helm 发布名称")
	}
	if namespace == "" {
		namespace = "default"
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	secrets, err := clients.Kube.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: fmt.Sprintf("owner=helm,name=%s", name),
	})
	if err != nil {
		return nil, fmt.Errorf("读取 Helm 发布记录失败: %v", err)
	}
	releases := make([]*kubeclient.HelmRelease, 0)
	for i := range secrets.Items {
		sec := &secrets.Items[i]
		if string(sec.Type) != "helm.sh/release.v1" {
			continue
		}
		release, err := kubeclient.DecodeHelmRelease(sec.Data["release"])
		if err != nil {
			continue
		}
		if release.Name != name {
			continue
		}
		releases = append(releases, release)
	}
	if len(releases) == 0 {
		// 某些集群的 Secret 可能缺少 Helm 标签，回退扫描同命名空间 release Secret。
		all, err := clients.Kube.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取 Helm 发布记录失败: %v", err)
		}
		for i := range all.Items {
			sec := &all.Items[i]
			if string(sec.Type) != "helm.sh/release.v1" {
				continue
			}
			release, err := kubeclient.DecodeHelmRelease(sec.Data["release"])
			if err != nil || release.Name != name {
				continue
			}
			releases = append(releases, release)
		}
	}
	if len(releases) == 0 {
		return nil, fmt.Errorf("未在集群中找到 Helm 发布 %s/%s 的存储记录", namespace, name)
	}
	sort.Slice(releases, func(i, j int) bool { return releases[i].Version < releases[j].Version })
	return releases, nil
}

func helmReleasesFor(ctx context.Context, a *crud.ActionContext) (string, string, string, []*kubeclient.HelmRelease, error) {
	name, namespace, cluster := actionScope(a)
	releases, err := helmReleaseHistory(ctx, cluster, namespace, name)
	if err != nil {
		return "", "", "", nil, err
	}
	return name, namespace, cluster, releases, nil
}

func helmValuesAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, _, _, releases, err := helmReleasesFor(ctx, a)
	if err != nil {
		return nil, err
	}
	latest := releases[len(releases)-1]
	config := latest.Config
	if config == nil {
		config = map[string]any{}
	}
	text := crud.MarshalYAML(config)
	if strings.TrimSpace(text) == "" {
		text = "{}\n"
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	return map[string]any{
		"name":       name,
		"chart":      latest.Chart.Metadata.Name,
		"version":    latest.Chart.Metadata.Version,
		"appVersion": latest.Chart.Metadata.AppVersion,
		"status":     latest.Info.Status,
		"values":     text,
		"lines":      lines,
	}, nil
}

func helmHistoryAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, _, _, releases, err := helmReleasesFor(ctx, a)
	if err != nil {
		return nil, err
	}
	revisions := make([]any, 0, len(releases))
	lines := make([]string, 0, len(releases))
	for _, rel := range releases {
		updated := rel.Info.LastDeployed
		if updated == "" {
			updated = rel.Info.FirstDeployed
		}
		revisions = append(revisions, map[string]any{
			"name":       rel.Name,
			"chart":      rel.Chart.Metadata.Name,
			"version":    rel.Chart.Metadata.Version,
			"appVersion": rel.Chart.Metadata.AppVersion,
			"status":     rel.Info.Status,
			"updated":    updated,
			"revision":   rel.Version,
		})
		lines = append(lines, fmt.Sprintf("Revision %d | Chart %s | 版本 %s | 应用版本 %s | 状态 %s | 更新 %s",
			rel.Version, rel.Chart.Metadata.Name, rel.Chart.Metadata.Version, rel.Chart.Metadata.AppVersion, rel.Info.Status, updated))
	}
	if len(lines) == 0 {
		lines = append(lines, "暂无版本历史")
	}
	return map[string]any{"name": name, "revisions": revisions, "lines": lines}, nil
}

func performHelmInstall(ctx context.Context, body map[string]any) (map[string]any, error) {
	name := mapString(body, "name", "")
	namespace := mapString(body, "namespace", "default")
	cluster := mapString(body, "cluster", "")
	if name == "" || cluster == "" {
		return nil, fmt.Errorf("Helm 应用名称和集群不能为空")
	}
	values, _, err := helmValuesFromBody(body)
	if err != nil {
		return nil, err
	}
	chart, repo, chartName, chartVersion, err := resolveHelmChartSource(ctx, body)
	if err != nil {
		return nil, err
	}
	cfg, err := newHelmConfiguration(ctx, cluster, namespace)
	if err != nil {
		return nil, err
	}
	install := action.NewInstall(cfg)
	install.ReleaseName = name
	install.Namespace = namespace
	install.Wait = true
	install.WaitForJobs = false
	install.Timeout = 3 * time.Minute
	install.CreateNamespace = false
	install.Description = mapString(body, "description", "Installed by Kcloude")
	rel, err := install.RunWithContext(ctx, chart, values)
	if err != nil {
		return nil, fmt.Errorf("安装 Helm 应用失败: %w", err)
	}
	summary := helmReleaseSummary(rel, repo)
	summary["name"] = name
	summary["namespace"] = namespace
	summary["cluster"] = cluster
	summary["chart"] = chartName
	summary["version"] = chartVersion
	summary["chartSource"] = mapString(body, "chartSource", "")
	return summary, nil
}

func helmBeforeCreate(_ context.Context, _ map[string]any) error {
	return fmt.Errorf("Helm 应用必须通过 Helm 操作安装，请先创建 helm-operations 任务")
}

func performHelmUpgrade(ctx context.Context, current, body map[string]any) (map[string]any, error) {
	merged := mergeWorkloadFields(current, body)
	name := mapString(merged, "name", "")
	namespace := mapString(merged, "namespace", "default")
	cluster := mapString(merged, "cluster", "")
	if name == "" || cluster == "" {
		return nil, fmt.Errorf("Helm 应用名称和集群不能为空")
	}
	values, valuesPresent, err := helmValuesFromBody(body)
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"repo", "chart", "version", "chartUrl", "chartName"} {
		if _, changed := body[key]; changed {
			delete(merged, "chartSource")
			break
		}
	}
	chart, repo, chartName, chartVersion, err := resolveHelmChartSource(ctx, merged)
	if err != nil {
		return nil, err
	}
	cfg, err := newHelmConfiguration(ctx, cluster, namespace)
	if err != nil {
		return nil, err
	}
	upgrade := action.NewUpgrade(cfg)
	upgrade.Namespace = namespace
	upgrade.Wait = true
	upgrade.Timeout = 3 * time.Minute
	upgrade.ReuseValues = !valuesPresent
	upgrade.Description = mapString(body, "description", "Upgraded by Kcloude")
	rel, err := upgrade.RunWithContext(ctx, name, chart, values)
	if err != nil {
		return nil, fmt.Errorf("升级 Helm 应用失败: %w", err)
	}
	summary := helmReleaseSummary(rel, repo)
	summary["name"] = name
	summary["namespace"] = namespace
	summary["cluster"] = cluster
	summary["chart"] = chartName
	summary["version"] = chartVersion
	summary["chartSource"] = mapString(merged, "chartSource", "")
	delete(body, "values")
	delete(body, "chartUrl")
	return summary, nil
}

func helmBeforeUpdate(_ context.Context, _ uint64, _, _ map[string]any) error {
	return fmt.Errorf("Helm 应用不支持直接编辑，请使用升级动作创建 Helm 操作")
}

func helmUpgradeAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	operation, err := enqueueHelmAppOperation(ctx, a, "upgrade", a.Body)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"operation": operation,
		"name":      mapString(operation, "name", ""),
		"status":    mapString(operation, "status", "Pending"),
		"message":   "Helm 升级操作已提交",
	}, nil
}

func performHelmRollback(ctx context.Context, current map[string]any, revision int) (map[string]any, error) {
	name := mapString(current, "name", "")
	namespace := mapString(current, "namespace", "default")
	cluster := mapString(current, "cluster", "")
	if name == "" || cluster == "" {
		return nil, fmt.Errorf("回滚缺少 Helm 应用名称或集群")
	}
	cfg, err := newHelmConfiguration(ctx, cluster, namespace)
	if err != nil {
		return nil, err
	}
	rollback := action.NewRollback(cfg)
	rollback.Version = revision
	rollback.Wait = true
	rollback.Timeout = 3 * time.Minute
	if err := rollback.Run(name); err != nil {
		return nil, fmt.Errorf("回滚 Helm 应用失败: %w", err)
	}
	history, err := action.NewHistory(cfg).Run(name)
	if err != nil {
		return nil, fmt.Errorf("读取回滚后的 Helm 历史失败: %w", err)
	}
	var latest *release.Release
	for _, rel := range history {
		if latest == nil || rel.Version > latest.Version {
			latest = rel
		}
	}
	if latest == nil {
		return nil, fmt.Errorf("回滚后未找到 Helm 发布记录")
	}
	repo := mapString(current, "repo", "-")
	updated := mergeWorkloadFields(current, helmReleaseSummary(latest, repo))
	return updated, nil
}

func helmRollbackAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	operation, err := enqueueHelmAppOperation(ctx, a, "rollback", a.Body)
	if err != nil {
		return nil, err
	}
	revision, _ := crud.Int(a.Body, "revision")
	return map[string]any{
		"operation": operation, "targetRevision": revision,
		"name": mapString(operation, "name", ""), "status": mapString(operation, "status", "Pending"),
		"message": fmt.Sprintf("Helm 回滚操作已提交（目标 revision %d）", revision),
	}, nil
}

func helmUninstallRelease(ctx context.Context, current map[string]any) error {
	name := mapString(current, "name", "")
	namespace := mapString(current, "namespace", "default")
	cluster := mapString(current, "cluster", "")
	if name == "" || cluster == "" {
		return fmt.Errorf("缺少 Helm 应用名称或集群")
	}
	cfg, err := newHelmConfiguration(ctx, cluster, namespace)
	if err != nil {
		return err
	}
	uninstall := action.NewUninstall(cfg)
	uninstall.Wait = true
	uninstall.Timeout = 3 * time.Minute
	uninstall.IgnoreNotFound = true
	if _, err := uninstall.Run(name); err != nil {
		return fmt.Errorf("卸载 Helm 应用失败: %w", err)
	}
	return nil
}

func helmBeforeDelete(_ context.Context, _ map[string]any) error {
	return fmt.Errorf("Helm 应用不支持直接删除，请使用卸载动作创建 Helm 操作")
}

func helmUninstallAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	operation, err := enqueueHelmAppOperation(ctx, a, "uninstall", a.Body)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"operation": operation, "name": mapString(operation, "name", ""),
		"status": mapString(operation, "status", "Pending"), "message": "Helm 卸载操作已提交",
	}, nil
}
