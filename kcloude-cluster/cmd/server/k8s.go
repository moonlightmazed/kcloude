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
	return nil, fmt.Errorf("集群版本升级涉及控制面与节点组件，请使用云厂商控制台或 kubeadm 操作，平台暂不直接执行")
}

func nodeActionClients(ctx context.Context, a *crud.ActionContext) (name, cluster string, clients *kubeclient.Clients, err error) {
	name = targetName(a.Current["name"])
	cluster = targetName(a.Current["cluster"])
	if name == "" {
		return "", "", nil, fmt.Errorf("缺少节点名称")
	}
	clients, err = kubeclient.ClientsForCluster(ctx, cluster)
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
	for _, pod := range pods.Items {
		if _, mirror := pod.Annotations["kubernetes.io/config.mirror"]; mirror {
			skipped++
			continue
		}
		isDaemonSet := false
		for _, ref := range pod.OwnerReferences {
			if ref.Kind == "DaemonSet" {
				isDaemonSet = true
				break
			}
		}
		if isDaemonSet {
			skipped++
			continue
		}
		eviction := &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace}}
		if err := clients.Kube.CoreV1().Pods(pod.Namespace).EvictV1(ctx, eviction); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			failed++
			continue
		}
		drained++
	}
	a.Current["taints"] = nodeTaintsText(node)
	a.Current["schedulable"] = false
	if _, err := a.Save(ctx); err != nil {
		return nil, err
	}
	return map[string]any{
		"name":    name,
		"drained": drained,
		"skipped": skipped,
		"failed":  failed,
		"lines": []string{fmt.Sprintf("%s 节点 %s 已隔离，驱逐 %d 个 Pod，跳过 %d 个 DaemonSet/静态 Pod，失败 %d 个",
			time.Now().Format("2006-01-02 15:04:05"), name, drained, skipped, failed)},
	}, nil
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
