package main

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeclient "kcloude/kcloude-common/k8s"
)

type inspectionItem struct {
	scope  string
	status string
	detail string
}

func collectInspectionItems(ctx context.Context, cluster string) []inspectionItem {
	items := []inspectionItem{}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return []inspectionItem{{scope: cluster, status: "failed", detail: "连接集群失败: " + err.Error()}}
	}
	if nodes, err := clients.Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{}); err != nil {
		items = append(items, inspectionItem{scope: cluster, status: "failed", detail: "读取节点失败: " + err.Error()})
	} else {
		ready := 0
		for _, n := range nodes.Items {
			for _, cond := range n.Status.Conditions {
				if cond.Type == "Ready" && cond.Status == "True" {
					ready++
					break
				}
			}
		}
		status := "passed"
		if len(nodes.Items) == 0 || ready < len(nodes.Items) {
			status = "warning"
		}
		items = append(items, inspectionItem{scope: cluster, status: status, detail: fmt.Sprintf("节点就绪 %d/%d", ready, len(nodes.Items))})
		// 节点资源压力（内存/磁盘/PID）往往先于节点 NotReady 出现，提前暴露有利于排查。
		pressured := make([]string, 0)
		for _, n := range nodes.Items {
			for _, cond := range n.Status.Conditions {
				if (cond.Type == "MemoryPressure" || cond.Type == "DiskPressure" || cond.Type == "PIDPressure") && cond.Status == "True" {
					pressured = append(pressured, n.Name)
					break
				}
			}
		}
		status = "passed"
		if len(pressured) > 0 {
			status = "warning"
		}
		items = append(items, inspectionItem{scope: cluster, status: status, detail: fmt.Sprintf("存在资源压力的节点 %d 个", len(pressured))})
	}
	if pods, err := clients.Kube.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{}); err != nil {
		items = append(items, inspectionItem{scope: cluster, status: "failed", detail: "读取 Pod 失败: " + err.Error()})
	} else {
		unhealthy := 0
		for _, pod := range pods.Items {
			if pod.Status.Phase != "Running" && pod.Status.Phase != "Succeeded" {
				unhealthy++
			}
		}
		status := "passed"
		if unhealthy > 0 {
			status = "warning"
		}
		items = append(items, inspectionItem{scope: cluster, status: status, detail: fmt.Sprintf("异常 Pod %d 个", unhealthy)})
		// 反复重启的 Pod 通常意味着崩溃循环或配置错误，单列一项便于定位。
		crashLooping := make([]string, 0)
		for _, pod := range pods.Items {
			if strings.HasPrefix(pod.Namespace, "kube-") {
				continue
			}
			for _, cs := range pod.Status.ContainerStatuses {
				if cs.RestartCount >= 10 {
					crashLooping = append(crashLooping, pod.Namespace+"/"+pod.Name)
					break
				}
			}
		}
		status = "passed"
		if len(crashLooping) > 0 {
			status = "warning"
		}
		items = append(items, inspectionItem{scope: cluster, status: status, detail: fmt.Sprintf("重启超过 10 次的 Pod %d 个", len(crashLooping))})
	}
	if deps, err := clients.Kube.AppsV1().Deployments(metav1.NamespaceAll).List(ctx, metav1.ListOptions{}); err != nil {
		items = append(items, inspectionItem{scope: cluster, status: "failed", detail: "读取 Deployment 失败: " + err.Error()})
	} else {
		unready := 0
		for _, d := range deps.Items {
			desired := int32(1)
			if d.Spec.Replicas != nil {
				desired = *d.Spec.Replicas
			}
			if d.Status.ReadyReplicas < desired {
				unready++
			}
		}
		status := "passed"
		if unready > 0 {
			status = "warning"
		}
		items = append(items, inspectionItem{scope: cluster, status: status, detail: fmt.Sprintf("未就绪 Deployment %d 个", unready)})
	}
	if pvcs, err := clients.Kube.CoreV1().PersistentVolumeClaims(metav1.NamespaceAll).List(ctx, metav1.ListOptions{}); err == nil {
		pending := 0
		for _, pvc := range pvcs.Items {
			if pvc.Status.Phase != corev1.ClaimBound {
				pending++
			}
		}
		status := "passed"
		if pending > 0 {
			status = "warning"
		}
		items = append(items, inspectionItem{scope: cluster, status: status, detail: fmt.Sprintf("未绑定 PVC %d 个", pending)})
	}
	return items
}
