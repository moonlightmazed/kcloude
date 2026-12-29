package main

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeclient "kcloude/kcloude-common/k8s"
)

func quantityString(q resource.Quantity, unit string) string {
	if unit == "cpu" {
		return fmt.Sprintf("%dm", q.MilliValue())
	}
	return q.String()
}

func addQuantity(dst *resource.Quantity, q resource.Quantity) {
	dst.Add(q)
}

func computeClusterResourceStats(ctx context.Context, clients *kubeclient.Clients) map[string]any {
	stats := map[string]any{}
	nodes, err := clients.Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return stats
	}
	var cpuCap, cpuAlloc, memCap, memAlloc, podCap resource.Quantity
	for _, node := range nodes.Items {
		if q, ok := node.Status.Capacity[corev1.ResourceCPU]; ok {
			addQuantity(&cpuCap, q)
		}
		if q, ok := node.Status.Allocatable[corev1.ResourceCPU]; ok {
			addQuantity(&cpuAlloc, q)
		}
		if q, ok := node.Status.Capacity[corev1.ResourceMemory]; ok {
			addQuantity(&memCap, q)
		}
		if q, ok := node.Status.Allocatable[corev1.ResourceMemory]; ok {
			addQuantity(&memAlloc, q)
		}
		if q, ok := node.Status.Capacity[corev1.ResourcePods]; ok {
			addQuantity(&podCap, q)
		}
	}
	var cpuReq, cpuLim, memReq, memLim resource.Quantity
	podReq, podLim := 0, 0
	pods, err := clients.Kube.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err == nil {
		for _, pod := range pods.Items {
			if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
				continue
			}
			podReq++
			if len(pod.Spec.Containers) > 0 {
				podLim++
			}
			for _, container := range pod.Spec.Containers {
				if q, ok := container.Resources.Requests[corev1.ResourceCPU]; ok {
					addQuantity(&cpuReq, q)
				}
				if q, ok := container.Resources.Limits[corev1.ResourceCPU]; ok {
					addQuantity(&cpuLim, q)
				}
				if q, ok := container.Resources.Requests[corev1.ResourceMemory]; ok {
					addQuantity(&memReq, q)
				}
				if q, ok := container.Resources.Limits[corev1.ResourceMemory]; ok {
					addQuantity(&memLim, q)
				}
			}
		}
	}
	stats["cpu"] = map[string]any{"capacity": quantityString(cpuCap, "cpu"), "allocatable": quantityString(cpuAlloc, "cpu"), "request": quantityString(cpuReq, "cpu"), "limit": quantityString(cpuLim, "cpu")}
	stats["memory"] = map[string]any{"capacity": memCap.String(), "allocatable": memAlloc.String(), "request": memReq.String(), "limit": memLim.String()}
	stats["pods"] = map[string]any{"capacity": podCap.Value(), "request": podReq, "limit": podLim}
	return stats
}

func deploymentStatus(ctx context.Context, clients *kubeclient.Clients, namespace, name string) map[string]any {
	deployment, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return map[string]any{"name": name, "namespace": namespace, "status": "NotInstalled", "message": "未安装"}
	}
	status := "Running"
	message := fmt.Sprintf("%d/%d 就绪", deployment.Status.ReadyReplicas, deployment.Status.Replicas)
	if deployment.Status.ReadyReplicas == 0 {
		status = "Degraded"
	}
	return map[string]any{"name": name, "namespace": namespace, "status": status, "message": message}
}

func computeComponentStatus(ctx context.Context, clients *kubeclient.Clients, cluster map[string]any) map[string]any {
	agentStatus := strings.TrimSpace(targetName(cluster["agentStatus"]))
	if agentStatus == "" {
		agentStatus = "NotApplicable"
	}
	components := []map[string]any{
		{"name": "agent", "status": agentStatus, "message": targetName(cluster["agentVersion"])},
		deploymentStatus(ctx, clients, "cattle-fleet-system", "fleet-agent"),
		deploymentStatus(ctx, clients, systemUpgradeNS, "system-upgrade-controller"),
	}
	tools := make([]map[string]any, 0)
	if deployments, err := clients.Kube.AppsV1().Deployments("").List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/managed-by=Helm"}); err == nil {
		for _, deployment := range deployments.Items {
			if len(tools) >= 20 {
				break
			}
			tools = append(tools, map[string]any{"name": deployment.Name, "namespace": deployment.Namespace, "status": "Running", "ready": deployment.Status.ReadyReplicas})
		}
	}
	return map[string]any{"components": components, "clusterTools": tools}
}
