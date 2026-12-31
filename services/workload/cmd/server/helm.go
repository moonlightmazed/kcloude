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
	"kcloude/kcloude-common/middleware"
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

type helmInstallOptions struct {
	Timeout                  time.Duration
	Wait                     bool
	NoHooks                  bool
	DisableOpenAPIValidation bool
}

func helmInstallOptionsFromBody(body map[string]any) (helmInstallOptions, error) {
	timeout, err := helmTimeoutFromBody(body)
	if err != nil {
		return helmInstallOptions{}, err
	}
	wait, err := helmBoolOption(body, "wait", false)
	if err != nil {
		return helmInstallOptions{}, err
	}
	noHooks, err := helmBoolOption(body, "noHooks", false)
	if err != nil {
		return helmInstallOptions{}, err
	}
	disableOpenAPI, err := helmBoolOption(body, "disableOpenAPIValidation", false)
	if err != nil {
		return helmInstallOptions{}, err
	}
	return helmInstallOptions{Timeout: timeout, Wait: wait, NoHooks: noHooks, DisableOpenAPIValidation: disableOpenAPI}, nil
}

func helmChartAnnotations(chartReq map[string]any) map[string]string {
	return helmStringMap(chartReq["annotations"])
}

func helmChartLabels(chartReq map[string]any) map[string]string {
	return helmStringMap(chartReq["labels"])
}

func helmStringMap(raw any) map[string]string {
	switch value := raw.(type) {
	case map[string]string:
		return value
	case map[string]any:
		out := map[string]string{}
		for key, item := range value {
			out[key] = fmt.Sprint(item)
		}
		return out
	default:
		return nil
	}
}

func helmReleaseLabelsWithChart(repo string, chartReq map[string]any) map[string]string {
	labels := helmReleaseLabels(repo)
	extra := helmChartLabels(chartReq)
	if len(extra) == 0 {
		return labels
	}
	if labels == nil {
		labels = map[string]string{}
	}
	for key, value := range extra {
		labels[key] = value
	}
	return labels
}

func helmChartValues(chartReq map[string]any) (map[string]any, error) {
	values, _, err := helmValuesFromBody(chartReq)
	return values, err
}

func performHelmInstall(ctx context.Context, body map[string]any) (map[string]any, error) {
	cluster := mapString(body, "cluster", "")
	namespace := mapString(body, "namespace", "default")
	if namespace == "" {
		namespace = "default"
	}
	if cluster == "" {
		return nil, fmt.Errorf("Helm 应用名称和集群不能为空")
	}
	if err := validateHelmNamespace(namespace); err != nil {
		return nil, err
	}
	projectID, err := helmProjectIDFromBody(body)
	if err != nil {
		return nil, err
	}
	charts, err := helmChartsFromBody(body, "")
	if err != nil {
		return nil, err
	}
	for _, chartReq := range charts {
		if err := validateHelmChartRequest(chartReq); err != nil {
			return nil, err
		}
	}
	options, err := helmInstallOptionsFromBody(body)
	if err != nil {
		return nil, err
	}
	if err := ensureHelmNamespace(ctx, cluster, namespace, projectID, middleware.ActorFromContext(ctx)); err != nil {
		return nil, err
	}
	releases := make([]map[string]any, 0, len(charts))
	completed := make([]string, 0, len(charts))
	for _, chartReq := range charts {
		request := cloneMap(chartReq)
		loaded, repo, chartName, chartVersion, resolveErr := resolveHelmChartSource(ctx, request)
		if resolveErr != nil {
			return map[string]any{"releases": releases, "completed": completed}, fmt.Errorf("解析 Helm Chart 失败: %w", resolveErr)
		}
		values, valuesErr := helmChartValues(request)
		if valuesErr != nil {
			return map[string]any{"releases": releases, "completed": completed}, valuesErr
		}
		helmApplyChartAnnotations(loaded, helmChartAnnotations(chartReq))
		cfg, cfgErr := newHelmConfiguration(ctx, cluster, namespace)
		if cfgErr != nil {
			return map[string]any{"releases": releases, "completed": completed}, cfgErr
		}
		releaseName := mapString(chartReq, "releaseName", "")
		install := action.NewInstall(cfg)
		install.Namespace = namespace
		install.Wait = options.Wait
		install.WaitForJobs = false
		install.Timeout = options.Timeout
		install.CreateNamespace = false
		install.DisableHooks = options.NoHooks
		install.DisableOpenAPIValidation = options.DisableOpenAPIValidation
		install.Description = mapString(chartReq, "description", mapString(body, "description", "Installed by Kcloude"))
		install.Labels = helmReleaseLabelsWithChart(repo, chartReq)
		force, _ := helmBoolOption(chartReq, "force", false)
		install.Force = force
		if releaseName == "" {
			releaseName = helmGenerateReleaseName(chartName)
		}
		install.ReleaseName = releaseName
		rel, runErr := install.RunWithContext(ctx, loaded, values)
		if runErr != nil {
			return map[string]any{"releases": releases, "completed": completed}, fmt.Errorf("安装 Helm 应用 %s 失败: %w", releaseName, runErr)
		}
		summary := helmReleaseSummary(rel, repo)
		summary["name"] = rel.Name
		summary["namespace"] = namespace
		summary["cluster"] = cluster
		summary["chart"] = chartName
		summary["version"] = chartVersion
		summary["chartSource"] = mapString(request, "chartSource", "")
		summary["projectId"] = projectID
		releases = append(releases, summary)
		completed = append(completed, rel.Name)
	}
	return map[string]any{"releases": releases, "completed": completed}, nil
}

func helmBeforeCreate(_ context.Context, _ map[string]any) error {
	return fmt.Errorf("Helm 应用必须通过 Helm 操作安装，请先创建 helm-operations 任务")
}

func helmReleaseExists(cfg *action.Configuration, name string) bool {
	history, err := action.NewHistory(cfg).Run(name)
	return err == nil && len(history) > 0
}

func performHelmUpgrade(ctx context.Context, current, body map[string]any) (map[string]any, error) {
	merged := mergeWorkloadFields(current, body)
	cluster := mapString(merged, "cluster", "")
	namespace := mapString(body, "namespace", mapString(current, "namespace", "default"))
	if namespace == "" {
		namespace = "default"
	}
	if cluster == "" {
		return nil, fmt.Errorf("Helm 应用名称和集群不能为空")
	}
	if err := validateHelmNamespace(namespace); err != nil {
		return nil, err
	}
	projectID, err := helmProjectIDFromBody(body)
	if err != nil {
		return nil, err
	}
	if projectID == 0 {
		projectID, _ = helmProjectIDFromBody(current)
	}
	charts, err := helmChartsFromBody(body, mapString(current, "name", ""))
	if err != nil {
		return nil, err
	}
	for _, chartReq := range charts {
		if mapString(chartReq, "releaseName", "") == "" {
			return nil, fmt.Errorf("升级操作每个 chart 都必须提供 releaseName")
		}
		if err := validateHelmChartRequest(chartReq); err != nil {
			return nil, err
		}
	}
	options, err := helmInstallOptionsFromBody(body)
	if err != nil {
		return nil, err
	}
	actionForce, err := helmBoolOption(body, "force", false)
	if err != nil {
		return nil, err
	}
	takeOwnership, err := helmBoolOption(body, "takeOwnership", false)
	if err != nil {
		return nil, err
	}
	cleanupOnFail, err := helmBoolOption(body, "cleanupOnFail", false)
	if err != nil {
		return nil, err
	}
	historyMax := 5
	if raw, exists := body["historyMax"]; exists && raw != nil {
		value, ok := crud.Int(body, "historyMax")
		if !ok || value < 0 {
			return nil, fmt.Errorf("historyMax 必须是非负整数")
		}
		if value > 0 {
			historyMax = value
		}
	}
	if err := ensureHelmNamespace(ctx, cluster, namespace, projectID, middleware.ActorFromContext(ctx)); err != nil {
		return nil, err
	}
	releases := make([]map[string]any, 0, len(charts))
	completed := make([]string, 0, len(charts))
	for _, chartReq := range charts {
		request := cloneMap(chartReq)
		loaded, repo, chartName, chartVersion, resolveErr := resolveHelmChartSource(ctx, request)
		if resolveErr != nil {
			return map[string]any{"releases": releases, "completed": completed}, fmt.Errorf("解析 Helm Chart 失败: %w", resolveErr)
		}
		values, valuesErr := helmChartValues(request)
		if valuesErr != nil {
			return map[string]any{"releases": releases, "completed": completed}, valuesErr
		}
		helmApplyChartAnnotations(loaded, helmChartAnnotations(chartReq))
		cfg, cfgErr := newHelmConfiguration(ctx, cluster, namespace)
		if cfgErr != nil {
			return map[string]any{"releases": releases, "completed": completed}, cfgErr
		}
		releaseName := mapString(chartReq, "releaseName", "")
		chartForce, _ := helmBoolOption(chartReq, "force", false)
		resetValues, _ := helmBoolOption(chartReq, "resetValues", false)
		description := mapString(chartReq, "description", mapString(body, "description", "Upgraded by Kcloude"))
		labels := helmReleaseLabelsWithChart(repo, chartReq)
		var rel *release.Release
		if !helmReleaseExists(cfg, releaseName) {
			install := action.NewInstall(cfg)
			install.ReleaseName = releaseName
			install.Namespace = namespace
			install.Wait = options.Wait
			install.WaitForJobs = false
			install.Timeout = options.Timeout
			install.CreateNamespace = false
			install.DisableHooks = options.NoHooks
			install.DisableOpenAPIValidation = options.DisableOpenAPIValidation
			install.Force = actionForce || chartForce
			install.TakeOwnership = takeOwnership
			install.Description = description
			install.Labels = labels
			rel, err = install.RunWithContext(ctx, loaded, values)
		} else {
			upgrade := action.NewUpgrade(cfg)
			upgrade.Namespace = namespace
			upgrade.Wait = options.Wait
			upgrade.Timeout = options.Timeout
			upgrade.DisableHooks = options.NoHooks
			upgrade.DisableOpenAPIValidation = options.DisableOpenAPIValidation
			upgrade.Force = actionForce || chartForce
			upgrade.ResetValues = resetValues
			upgrade.ReuseValues = false
			upgrade.TakeOwnership = takeOwnership
			upgrade.CleanupOnFail = cleanupOnFail
			upgrade.MaxHistory = historyMax
			upgrade.Install = true
			upgrade.Description = description
			upgrade.Labels = labels
			rel, err = upgrade.RunWithContext(ctx, releaseName, loaded, values)
		}
		if err != nil {
			return map[string]any{"releases": releases, "completed": completed}, fmt.Errorf("升级 Helm 应用 %s 失败: %w", releaseName, err)
		}
		summary := helmReleaseSummary(rel, repo)
		summary["name"] = rel.Name
		summary["namespace"] = namespace
		summary["cluster"] = cluster
		summary["chart"] = chartName
		summary["version"] = chartVersion
		summary["chartSource"] = mapString(request, "chartSource", "")
		summary["projectId"] = projectID
		releases = append(releases, summary)
		completed = append(completed, rel.Name)
	}
	result := map[string]any{"releases": releases, "completed": completed}
	if len(releases) > 0 {
		for key, value := range releases[0] {
			result[key] = value
		}
	}
	return result, nil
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
	if revision < 1 {
		return nil, fmt.Errorf("回滚需要正整数 revision")
	}
	repo := strings.TrimSpace(mapString(current, "repo", ""))
	if repo == "" || repo == "-" {
		return nil, fmt.Errorf("当前 Helm 应用缺少 Catalog 仓库信息，无法定位目标 revision 的 Chart")
	}
	releases, err := helmReleaseHistory(ctx, cluster, namespace, name)
	if err != nil {
		return nil, err
	}
	var target *kubeclient.HelmRelease
	for _, rel := range releases {
		if rel.Version == revision {
			target = rel
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("未找到目标 revision %d", revision)
	}
	if target.Chart.Metadata.Name == "" {
		return nil, fmt.Errorf("目标 revision %d 缺少 Chart 元数据", revision)
	}
	values := target.Config
	if values == nil {
		values = map[string]any{}
	}
	body := map[string]any{
		"repo": repo, "chartName": target.Chart.Metadata.Name, "version": target.Chart.Metadata.Version,
		"values": values, "resetValues": true, "wait": true, "timeout": "5m", "historyMax": 5,
		"description": fmt.Sprintf("Rolled back to revision %d by Kcloude", revision),
	}
	result, err := performHelmUpgrade(ctx, current, body)
	if err != nil {
		return nil, err
	}
	summary := map[string]any{}
	if list, ok := result["releases"].([]map[string]any); ok && len(list) > 0 {
		summary = list[0]
	} else {
		for key, value := range result {
			if key != "releases" && key != "completed" {
				summary[key] = value
			}
		}
	}
	updated := mergeWorkloadFields(current, summary)
	updated["name"] = name
	updated["namespace"] = namespace
	updated["cluster"] = cluster
	updated["repo"] = repo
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

func helmUninstallReleaseWithOptions(ctx context.Context, current, options map[string]any) error {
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
	timeout, err := helmTimeoutFromBody(options)
	if err != nil {
		return err
	}
	dryRun, err := helmBoolOption(options, "dryRun", false)
	if err != nil {
		return err
	}
	keepHistory, err := helmBoolOption(options, "keepHistory", false)
	if err != nil {
		return err
	}
	noHooks, err := helmBoolOption(options, "noHooks", false)
	if err != nil {
		return err
	}
	uninstall := action.NewUninstall(cfg)
	uninstall.Wait = true
	uninstall.Timeout = timeout
	uninstall.IgnoreNotFound = true
	uninstall.DryRun = dryRun
	uninstall.KeepHistory = keepHistory
	uninstall.DisableHooks = noHooks
	uninstall.Description = mapString(options, "description", "Uninstalled by Kcloude")
	if _, err := uninstall.Run(name); err != nil {
		return fmt.Errorf("卸载 Helm 应用失败: %w", err)
	}
	return nil
}

func helmUninstallRelease(ctx context.Context, current map[string]any) error {
	return helmUninstallReleaseWithOptions(ctx, current, map[string]any{})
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
