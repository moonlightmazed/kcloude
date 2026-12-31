package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	kubeclient "kcloude/kcloude-common/k8s"
)

func fleetGitRepoLogs(ctx context.Context, clients *kubeclient.Clients, namespace, name string) (map[string]any, error) {
	repo, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	jobs, err := clients.Kube.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 GitJob 失败: %w", err)
	}
	var latestJob *batchJobRef
	for i := range jobs.Items {
		job := &jobs.Items[i]
		matched := strings.HasPrefix(job.Name, name+"-")
		for _, ref := range job.OwnerReferences {
			if ref.UID == repo.GetUID() {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if latestJob == nil || job.CreationTimestamp.After(latestJob.created) {
			latestJob = &batchJobRef{name: job.Name, created: job.CreationTimestamp.Time}
		}
	}
	if latestJob == nil {
		return nil, fmt.Errorf("未找到 GitJob Pod")
	}
	pods, err := clients.Kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + latestJob.name})
	if err != nil {
		return nil, fmt.Errorf("读取 GitJob Pod 失败: %w", err)
	}
	var latestPod *corev1.Pod
	for i := range pods.Items {
		pod := &pods.Items[i]
		if latestPod == nil || pod.CreationTimestamp.After(latestPod.CreationTimestamp.Time) {
			latestPod = pod
		}
	}
	if latestPod == nil {
		return nil, fmt.Errorf("未找到 GitJob Pod")
	}
	container := ""
	for _, item := range latestPod.Spec.Containers {
		if item.Name == "fleet" {
			container = item.Name
			break
		}
	}
	if container == "" {
		for _, item := range latestPod.Spec.InitContainers {
			if item.Name == "gitcloner-initializer" {
				container = item.Name
				break
			}
		}
	}
	if container == "" && len(latestPod.Spec.Containers) > 0 {
		container = latestPod.Spec.Containers[0].Name
	}
	if container == "" {
		return nil, fmt.Errorf("GitJob Pod 没有可读取日志的容器")
	}
	stream, err := clients.Kube.CoreV1().Pods(namespace).GetLogs(latestPod.Name, &corev1.PodLogOptions{Container: container}).Stream(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 GitJob 日志失败: %w", err)
	}
	defer stream.Close()
	raw, err := io.ReadAll(io.LimitReader(stream, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("读取 GitJob 日志失败: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = []string{"暂无日志"}
	}
	return map[string]any{
		"name":      name,
		"namespace": namespace,
		"job":       latestJob.name,
		"pod":       latestPod.Name,
		"container": container,
		"lines":     lines,
	}, nil
}

type batchJobRef struct {
	name    string
	created time.Time
}

func fleetGitRepoResources(ctx context.Context, clients *kubeclient.Clients, namespace, name string) (map[string]any, error) {
	repo, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	status, _ := repo.Object["status"].(map[string]any)
	if status == nil {
		status = map[string]any{}
	}
	resources := normalizeFleetResourceList(status["resources"])
	counts := mapStringAny(status["resourceCounts"])
	state := nestedString(status, "display", "state")
	if state == "" {
		state = highestFleetResourceState(resources)
	}
	message := nestedString(status, "display", "message")
	return map[string]any{
		"name":           name,
		"namespace":      namespace,
		"state":          state,
		"message":        message,
		"resources":      resources,
		"resourceCounts": counts,
	}, nil
}

func fleetBundleDeploymentResources(ctx context.Context, clients *kubeclient.Clients, namespace, name string) (map[string]any, error) {
	bd, err := clients.Dynamic.Resource(gvrFleetBundleDeployments).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	status, _ := bd.Object["status"].(map[string]any)
	if status == nil {
		status = map[string]any{}
	}
	modified := normalizeFleetMapList(status["modifiedStatus"])
	nonReady := normalizeFleetMapList(status["nonReadyStatus"])
	resources := normalizeFleetResourceList(status["resources"])
	state := "Ready"
	if len(modified) > 0 {
		state = "OutOfSync"
	}
	return map[string]any{
		"name":           name,
		"namespace":      namespace,
		"state":          state,
		"ready":          boolValueFromAny(status["ready"]),
		"nonModified":    boolValueFromAny(status["nonModified"]),
		"syncGeneration": int64Value(status["syncGeneration"]),
		"resourceCounts": mapStringAny(status["resourceCounts"]),
		"modifiedStatus": modified,
		"nonReadyStatus": nonReady,
		"resources":      resources,
	}, nil
}

func fleetForceSyncBundleDeployment(ctx context.Context, clients *kubeclient.Clients, namespace, name string) (map[string]any, error) {
	current, err := clients.Dynamic.Resource(gvrFleetBundleDeployments).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	generation, _, _ := unstructured.NestedInt64(current.Object, "spec", "options", "forceSyncGeneration")
	syncGeneration, _, _ := unstructured.NestedInt64(current.Object, "status", "syncGeneration")
	next := generation + 1
	if next <= 0 || next == syncGeneration {
		next++
	}
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"options": map[string]any{"forceSyncGeneration": next}}})
	updated, err := clients.Dynamic.Resource(gvrFleetBundleDeployments).Namespace(namespace).Patch(
		ctx, name, types.MergePatchType, patch, metav1.PatchOptions{},
	)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"message":  "BundleDeployment 强制同步已触发",
		"resource": fleetResourceView("BundleDeployment", updated),
	}, nil
}

func fleetCorrectBundleDeploymentDriftOptions(ctx context.Context, clients *kubeclient.Clients, namespace, name string, enabled bool, force, keepFailHistory *bool) (map[string]any, error) {
	current, err := clients.Dynamic.Resource(gvrFleetBundleDeployments).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	labels := current.GetLabels()
	repoName := strings.TrimSpace(labels["fleet.cattle.io/repo-name"])
	workspace := strings.TrimSpace(labels["fleet.cattle.io/bundle-namespace"])
	if repoName == "" || workspace == "" {
		return nil, fmt.Errorf("无法定位父 GitRepo：BundleDeployment 缺少 fleet.cattle.io/repo-name 或 bundle-namespace 标签")
	}
	repo, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(workspace).Get(ctx, repoName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("父 GitRepo %s/%s 不存在", workspace, repoName)
		}
		return nil, fmt.Errorf("读取父 GitRepo %s/%s 失败: %w", workspace, repoName, err)
	}
	correctDrift := map[string]any{}
	if existing, ok := mapMap(repo.Object, "spec")["correctDrift"].(map[string]any); ok {
		for key, value := range existing {
			correctDrift[key] = value
		}
	}
	correctDrift["enabled"] = enabled
	if force != nil {
		correctDrift["force"] = *force
	}
	if keepFailHistory != nil {
		correctDrift["keepFailHistory"] = *keepFailHistory
	}
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"correctDrift": correctDrift}})
	if _, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(workspace).Patch(
		ctx, repoName, types.MergePatchType, patch, metav1.PatchOptions{},
	); err != nil {
		return nil, fmt.Errorf("更新父 GitRepo %s/%s 漂移策略失败: %w", workspace, repoName, err)
	}
	view := fleetResourceView("BundleDeployment", current)
	return map[string]any{
		"message":      fmt.Sprintf("漂移纠正策略已更新；影响范围是整个 GitRepo %s/%s", workspace, repoName),
		"gitRepo":      workspace + "/" + repoName,
		"affects":      "gitRepo:" + workspace + "/" + repoName,
		"correctDrift": correctDrift,
		"resource":     view,
	}, nil
}

func normalizeFleetResourceList(value any) []map[string]any {
	items := normalizeFleetMapList(value)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		normalized := map[string]any{}
		for _, key := range []string{"apiVersion", "kind", "type", "id", "namespace", "name", "state", "error", "transitioning", "message", "incompleteState"} {
			if v, ok := item[key]; ok {
				normalized[key] = v
			}
		}
		if perCluster, ok := item["perClusterState"].(map[string]any); ok {
			normalized["perClusterState"] = perCluster
		}
		out = append(out, normalized)
	}
	return out
}

func normalizeFleetMapList(value any) []map[string]any {
	raw, _ := value.([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if mapped, ok := item.(map[string]any); ok {
			out = append(out, mapped)
		}
	}
	return out
}

func mapStringAny(value any) map[string]any {
	if mapped, ok := value.(map[string]any); ok && mapped != nil {
		return mapped
	}
	return map[string]any{}
}

func highestFleetResourceState(resources []map[string]any) string {
	rank := map[string]int{
		"Ready": 1, "NotReady": 2, "Pending": 3, "OutOfSync": 4,
		"Modified": 5, "WaitApplied": 6, "ErrApplied": 7,
	}
	best := ""
	bestRank := 0
	for _, item := range resources {
		state := strings.TrimSpace(fmt.Sprint(item["state"]))
		if value := rank[state]; value > bestRank {
			bestRank = value
			best = state
		}
	}
	if best == "" {
		return "Ready"
	}
	return best
}

func sortedFleetResourceNames(resources []map[string]any) []string {
	names := make([]string, 0, len(resources))
	for _, item := range resources {
		names = append(names, fmt.Sprint(item["name"]))
	}
	sort.Strings(names)
	return names
}
