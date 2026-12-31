package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

func selfCheckClusterAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := targetName(a.Current["name"])
	if name == "" {
		return nil, fmt.Errorf("缺少集群名称")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("连接集群失败: %v", err)
	}
	nodes, err := clients.Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取集群节点失败: %v", err)
	}
	issues := make([]string, 0)
	ready := 0
	for _, node := range nodes.Items {
		nodeReady := false
		for _, cond := range node.Status.Conditions {
			if cond.Type == corev1.NodeReady && cond.Status == corev1.ConditionTrue {
				nodeReady = true
				break
			}
		}
		if nodeReady {
			ready++
		} else {
			issues = append(issues, fmt.Sprintf("节点 %s 未就绪", node.Name))
		}
	}
	if len(nodes.Items) == 0 {
		issues = append(issues, "集群中没有节点")
	}
	now := crud.Now()
	result := "通过"
	if len(issues) > 0 {
		result = "需关注"
	}
	a.Current["status"] = map[bool]string{true: "Healthy", false: "Degraded"}[len(issues) == 0]
	a.Current["nodes"] = len(nodes.Items)
	a.Current["readyNodes"] = ready
	a.Current["lastCheckAt"] = now
	a.Current["lastCheckResult"] = result
	a.Current["updatedAt"] = now
	if _, err := a.Save(ctx); err != nil {
		return nil, err
	}
	return map[string]any{
		"cluster":   name,
		"result":    result,
		"issues":    issues,
		"checkedAt": now,
	}, nil
}

func upgradeClusterAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	return upgradeKubernetesAction(ctx, a)
}

func nodeActionClients(ctx context.Context, a *crud.ActionContext) (name, cluster string, clients *kubeclient.Clients, err error) {
	name = targetName(a.Current["name"])
	cluster = targetName(a.Current["cluster"])
	if name == "" {
		return "", "", nil, fmt.Errorf("缺少节点名称")
	}
	clients, err = kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return "", "", nil, err
	}
	return name, cluster, clients, nil
}

func nodeCordonAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, _, clients, err := nodeActionClients(ctx, a)
	if err != nil {
		return nil, err
	}
	node, err := clients.Kube.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取节点失败: %v", err)
	}
	node.Spec.Unschedulable = true
	if _, err := clients.Kube.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{}); err != nil {
		return nil, fmt.Errorf("隔离节点失败: %v", err)
	}
	a.Current["taints"] = nodeTaintsText(node)
	a.Current["schedulable"] = false
	return a.Save(ctx)
}

func nodeUncordonAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, _, clients, err := nodeActionClients(ctx, a)
	if err != nil {
		return nil, err
	}
	node, err := clients.Kube.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取节点失败: %v", err)
	}
	node.Spec.Unschedulable = false
	if _, err := clients.Kube.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{}); err != nil {
		return nil, fmt.Errorf("恢复调度失败: %v", err)
	}
	a.Current["taints"] = nodeTaintsText(node)
	a.Current["schedulable"] = true
	return a.Save(ctx)
}

func nodeDrainAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, _, clients, err := nodeActionClients(ctx, a)
	if err != nil {
		return nil, err
	}
	opts, err := drainOptionsFromBody(a.Body)
	if err != nil {
		return nil, err
	}
	node, err := clients.Kube.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取节点失败: %v", err)
	}
	node.Spec.Unschedulable = true
	if _, err := clients.Kube.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{}); err != nil {
		return nil, fmt.Errorf("隔离节点失败: %v", err)
	}
	pods, err := clients.Kube.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{
		FieldSelector: "spec.nodeName=" + name,
	})
	if err != nil {
		return nil, fmt.Errorf("读取节点 Pod 失败: %v", err)
	}
	drained, skipped, failed := 0, 0, 0
	blocked := make([]string, 0)
	blockedReasons := make([]string, 0)
	deadline := time.Now().Add(opts.Timeout)
	for _, pod := range pods.Items {
		skip, reason := drainPodBlockReason(pod, opts)
		if skip {
			skipped++
			continue
		}
		if reason != "" {
			failed++
			blocked = append(blocked, pod.Namespace+"/"+pod.Name)
			blockedReasons = append(blockedReasons, pod.Namespace+"/"+pod.Name+": "+reason)
			continue
		}
		eviction := &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace}}
		evicted := false
		// PodDisruptionBudget 暂不允许驱逐时 API 返回 429，按退避重试，而不是立刻记为失败。
		for attempt := 0; attempt < 4; attempt++ {
			err := clients.Kube.CoreV1().Pods(pod.Namespace).EvictV1(ctx, eviction)
			if err == nil || apierrors.IsNotFound(err) {
				evicted = true
				break
			}
			if (!apierrors.IsTooManyRequests(err) && !apierrors.IsConflict(err)) || time.Now().After(deadline) {
				break
			}
			time.Sleep(time.Duration(attempt+1) * time.Second)
		}
		if evicted {
			drained++
		} else {
			failed++
			blocked = append(blocked, pod.Namespace+"/"+pod.Name)
			blockedReasons = append(blockedReasons, pod.Namespace+"/"+pod.Name+": 驱逐失败、PodDisruptionBudget 限制或超时")
		}
	}
	waitTimeout := opts.Timeout / 3
	if waitTimeout > 15*time.Second {
		waitTimeout = 15 * time.Second
	}
	if waitTimeout < time.Second {
		waitTimeout = time.Second
	}
	remaining := waitNodePodsGone(ctx, clients, name, waitTimeout)
	a.Current["taints"] = nodeTaintsText(node)
	a.Current["schedulable"] = false
	if _, err := a.Save(ctx); err != nil {
		return nil, err
	}
	summary := fmt.Sprintf("节点 %s 已隔离，驱逐 %d 个 Pod，跳过 %d 个 DaemonSet/静态 Pod，%d 个受 PDB 等限制未能驱逐，%d 个仍在终止中",
		name, drained, skipped, failed, len(remaining))
	lines := []string{time.Now().Format("2006-01-02 15:04:05") + " " + summary}
	for _, item := range blocked {
		lines = append(lines, "未驱逐: "+item)
	}
	for _, item := range remaining {
		lines = append(lines, "终止中: "+item)
	}
	for _, item := range blockedReasons {
		lines = append(lines, "未驱逐原因: "+item)
	}
	return map[string]any{
		"name":           name,
		"drained":        drained,
		"skipped":        skipped,
		"failed":         failed,
		"remaining":      remaining,
		"blocked":        blocked,
		"blockedReasons": blockedReasons,
		"lines":          lines,
		"options": map[string]any{
			"ignoreDaemonSets": opts.IgnoreDaemonSets, "deleteEmptyDirData": opts.DeleteEmptyDirData,
			"force": opts.Force, "timeoutSeconds": int(opts.Timeout / time.Second),
		},
	}, nil
}

// waitNodePodsGone 等待节点上的业务 Pod（排除 DaemonSet 与静态 Pod）退出，超时后返回仍在运行的 Pod。
func waitNodePodsGone(ctx context.Context, clients *kubeclient.Clients, node string, timeout time.Duration) []string {
	deadline := time.Now().Add(timeout)
	for {
		remaining := listDrainablePods(ctx, clients, node)
		if len(remaining) == 0 || time.Now().After(deadline) {
			return remaining
		}
		time.Sleep(3 * time.Second)
	}
}

func listDrainablePods(ctx context.Context, clients *kubeclient.Clients, node string) []string {
	pods, err := clients.Kube.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{
		FieldSelector: "spec.nodeName=" + node,
	})
	if err != nil {
		return nil
	}
	out := make([]string, 0)
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp == nil && pod.Status.Phase == corev1.PodSucceeded {
			continue
		}
		if _, mirror := pod.Annotations["kubernetes.io/config.mirror"]; mirror {
			continue
		}
		isDaemonSet := false
		for _, ref := range pod.OwnerReferences {
			if ref.Kind == "DaemonSet" {
				isDaemonSet = true
				break
			}
		}
		if !isDaemonSet {
			out = append(out, pod.Namespace+"/"+pod.Name)
		}
	}
	return out
}

func nodeTaintsText(node *corev1.Node) string {
	parts := make([]string, 0, len(node.Spec.Taints))
	for _, t := range node.Spec.Taints {
		parts = append(parts, t.Key+":"+string(t.Effect))
	}
	if len(parts) == 0 {
		return "无"
	}
	return strings.Join(parts, ", ")
}
