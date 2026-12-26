package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/middleware"
)

func opsClusterNames(ctx context.Context) ([]string, error) {
	target := strings.TrimRight(config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/api/cluster/clusters?page=1&pageSize=100", nil)
	if err != nil {
		return nil, err
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取集群列表失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("读取集群列表失败: HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析集群列表失败: %w", err)
	}
	names := make([]string, 0, len(parsed.Data))
	for _, row := range parsed.Data {
		name := strings.TrimSpace(fmt.Sprint(row["name"]))
		if name != "" && name != "<nil>" {
			names = append(names, name)
		}
	}
	return names, nil
}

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

func performInspection(ctx context.Context, current map[string]any) (map[string]any, []string, error) {
	target := strings.TrimSpace(fmt.Sprint(current["cluster"]))
	if target == "<nil>" {
		target = ""
	}
	clusters, err := opsClusterNames(ctx)
	if err != nil {
		return current, nil, err
	}
	if target != "" && target != "全部" {
		filtered := make([]string, 0, 1)
		for _, c := range clusters {
			if c == target {
				filtered = append(filtered, c)
			}
		}
		clusters = filtered
	}
	if len(clusters) == 0 {
		return current, nil, fmt.Errorf("没有可巡检的集群")
	}
	start := time.Now()
	totalPassed, totalWarnings, totalFailed := 0, 0, 0
	lines := make([]string, 0, len(clusters)*6)
	details := make([]inspectionItem, 0, len(clusters)*5)
	for _, cluster := range clusters {
		clusterItems := collectInspectionItems(ctx, cluster)
		p, w, f := 0, 0, 0
		ls := make([]string, 0, len(clusterItems))
		for _, item := range clusterItems {
			switch item.status {
			case "failed":
				f++
			case "warning":
				w++
			default:
				p++
			}
			ls = append(ls, fmt.Sprintf("[%s] %s", cluster, item.detail))
		}
		totalPassed += p
		totalWarnings += w
		totalFailed += f
		lines = append(lines, ls...)
		details = append(details, clusterItems...)
	}
	current["lastRun"] = crud.Now()
	current["duration"] = time.Since(start).Round(time.Second).String()
	current["passed"] = totalPassed
	current["warnings"] = totalWarnings
	current["failed"] = totalFailed
	current["lastDetails"] = details
	current["lastItems"] = len(details)
	// 警告与失败都应引起关注，不能把“有警告”的任务显示成“完成”。
	switch {
	case totalFailed > 0:
		current["status"] = "需关注"
	case totalWarnings > 0:
		current["status"] = "有警告"
	default:
		current["status"] = "完成"
	}
	return current, lines, nil
}

func runInspectionAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	updated, lines, err := performInspection(ctx, a.Current)
	if err != nil {
		return nil, err
	}
	for k, v := range updated {
		a.Current[k] = v
	}
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for k, v := range saved {
		out[k] = v
	}
	out["lines"] = lines
	return out, nil
}
