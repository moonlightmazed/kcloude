package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

func helmReleasesFor(ctx context.Context, a *crud.ActionContext) (string, string, string, []*kubeclient.HelmRelease, error) {
	name, namespace, cluster := actionScope(a)
	if name == "" {
		return "", "", "", nil, fmt.Errorf("缺少 Helm 发布名称")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return "", "", "", nil, err
	}
	secrets, err := clients.Kube.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: fmt.Sprintf("owner=helm,name=%s", name),
	})
	if err != nil {
		return "", "", "", nil, fmt.Errorf("读取 Helm 发布记录失败: %v", err)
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
			return "", "", "", nil, fmt.Errorf("读取 Helm 发布记录失败: %v", err)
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
		return "", "", "", nil, fmt.Errorf("未在集群中找到 Helm 发布 %s/%s 的存储记录", namespace, name)
	}
	sort.Slice(releases, func(i, j int) bool { return releases[i].Version < releases[j].Version })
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

func helmUnsupported(action string) crud.ActionFunc {
	return func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
		return nil, fmt.Errorf("平台仅支持通过 Helm Release Secret 读取发布信息，%s 操作需要安装 Helm 控制器或使用 GitOps 扩展", action)
	}
}

func helmBeforeCreate(ctx context.Context, body map[string]any) error {
	return fmt.Errorf("平台暂不支持直接安装 Helm 应用，请使用 Helm 客户端或 GitOps 工具安装后重新导入集群")
}

func helmBeforeDelete(ctx context.Context, current map[string]any) error {
	return fmt.Errorf("Helm 发布由集群同步管理，请使用 Helm 客户端卸载后重新导入集群")
}

func helmBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	return fmt.Errorf("Helm 发布信息由集群 Release Secret 同步维护，不支持直接编辑")
}
