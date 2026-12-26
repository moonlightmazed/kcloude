package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/config"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/middleware"
)

type scanCheck struct {
	item       string
	category   string
	severity   string
	status     string
	finding    string
	suggestion string
}

func listScanClusters(ctx context.Context) ([]string, error) {
	target := strings.TrimRight(config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"), "/")
	client := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/api/cluster/clusters?page=1&pageSize=100", nil)
	if err != nil {
		return nil, err
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取集群列表失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("读取集群列表失败: HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Code int              `json:"code"`
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析集群列表失败: %w", err)
	}
	names := make([]string, 0, len(parsed.Data))
	for _, row := range parsed.Data {
		if name := strings.TrimSpace(fmt.Sprint(row["name"])); name != "" && name != "<nil>" {
			names = append(names, name)
		}
	}
	return names, nil
}

// scanSystemNamespace 是安全扫描忽略的系统命名空间：其中的组件由 Kubernetes 发行版维护，不应计为业务风险。
func scanSystemNamespace(ns string) bool {
	return strings.HasPrefix(ns, "kube-")
}

// replaceScanChecks 用本次扫描结果整体替换某集群的检查项，避免已修复的问题残留为过期记录。
func replaceScanChecks(ctx context.Context, conn *sql.DB, cluster string, checks []scanCheck, now string) error {
	if _, err := conn.ExecContext(ctx,
		"DELETE FROM `security_checks` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.target')) = ?", cluster,
	); err != nil {
		return err
	}
	for _, check := range checks {
		data := map[string]any{
			"category":   check.category,
			"item":       check.item,
			"target":     cluster,
			"severity":   check.severity,
			"status":     check.status,
			"finding":    check.finding,
			"suggestion": check.suggestion,
			"scannedAt":  now,
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "INSERT INTO `security_checks` (name, data) VALUES (?, ?)", check.item, raw); err != nil {
			return err
		}
	}
	return nil
}

func scanClusterChecks(ctx context.Context, cluster string) []scanCheck {
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return []scanCheck{{
			item: "集群连通性检查", category: "集群安全", severity: "高危", status: "Fail",
			finding:    fmt.Sprintf("无法连接集群或读取凭据失败: %v", err),
			suggestion: "检查 kubeconfig、集群网络连通性以及平台保存的集群凭据",
		}}
	}
	pods, err := clients.Kube.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return []scanCheck{{
			item: "集群连通性检查", category: "集群安全", severity: "高危", status: "Fail",
			finding:    fmt.Sprintf("读取 Pod 列表失败: %v", err),
			suggestion: "检查凭据权限是否包含集群级只读访问",
		}}
	}
	privileged := make([]string, 0)
	latestImages := make([]string, 0)
	rootUsers := make([]string, 0)
	missingLimits := make([]string, 0)
	podNamespaces := map[string]bool{}
	for _, pod := range pods.Items {
		if scanSystemNamespace(pod.Namespace) {
			continue
		}
		podNamespaces[pod.Namespace] = true
		unsafe := pod.Spec.HostNetwork || pod.Spec.HostPID || pod.Spec.HostIPC
		podNonRoot := pod.Spec.SecurityContext != nil && pod.Spec.SecurityContext.RunAsNonRoot != nil && *pod.Spec.SecurityContext.RunAsNonRoot
		podRootRisk := false
		limitRisk := false
		containers := append([]corev1.Container{}, pod.Spec.Containers...)
		containers = append(containers, pod.Spec.InitContainers...)
		for _, c := range containers {
			if c.SecurityContext != nil && c.SecurityContext.Privileged != nil && *c.SecurityContext.Privileged {
				unsafe = true
			}
			cNonRoot := c.SecurityContext != nil && c.SecurityContext.RunAsNonRoot != nil && *c.SecurityContext.RunAsNonRoot
			cRunAsZero := c.SecurityContext != nil && c.SecurityContext.RunAsUser != nil && *c.SecurityContext.RunAsUser == 0
			if cRunAsZero || (!podNonRoot && !cNonRoot) {
				podRootRisk = true
			}
			if _, ok := c.Resources.Limits[corev1.ResourceCPU]; !ok {
				limitRisk = true
			}
			if _, ok := c.Resources.Limits[corev1.ResourceMemory]; !ok {
				limitRisk = true
			}
			image := strings.TrimSpace(c.Image)
			if image == "" || strings.Contains(image, "@sha256:") {
				continue
			}
			last := image
			if i := strings.LastIndex(image, "/"); i >= 0 {
				last = image[i+1:]
			}
			if !strings.Contains(last, ":") || strings.HasSuffix(last, ":latest") {
				latestImages = append(latestImages, fmt.Sprintf("%s/%s:%s", pod.Namespace, pod.Name, image))
			}
		}
		if unsafe {
			privileged = append(privileged, pod.Namespace+"/"+pod.Name)
		}
		if podRootRisk {
			rootUsers = append(rootUsers, pod.Namespace+"/"+pod.Name)
		}
		if limitRisk {
			missingLimits = append(missingLimits, pod.Namespace+"/"+pod.Name)
		}
	}
	checks := make([]scanCheck, 0, 2)
	if len(privileged) > 0 {
		sample := privileged
		if len(sample) > 5 {
			sample = sample[:5]
		}
		checks = append(checks, scanCheck{
			item: "特权容器与宿主机命名空间检查", category: "Pod 安全", severity: "高危", status: "Fail",
			finding:    fmt.Sprintf("发现 %d 个 Pod 使用特权容器或共享宿主机命名空间：%s", len(privileged), strings.Join(sample, ", ")),
			suggestion: "移除 privileged、hostNetwork/hostPID/hostIPC，或改用最小权限的安全上下文",
		})
	} else {
		checks = append(checks, scanCheck{
			item: "特权容器与宿主机命名空间检查", category: "Pod 安全", severity: "高危", status: "Pass",
			finding: "未发现特权容器或共享宿主机命名空间的 Pod", suggestion: "继续保持最小权限配置",
		})
	}
	if len(latestImages) > 0 {
		sample := latestImages
		if len(sample) > 5 {
			sample = sample[:5]
		}
		checks = append(checks, scanCheck{
			item: "容器镜像标签检查", category: "镜像安全", severity: "中危", status: "Warn",
			finding:    fmt.Sprintf("发现 %d 个容器使用 latest 或未固定标签镜像：%s", len(latestImages), strings.Join(sample, ", ")),
			suggestion: "为镜像固定明确版本或摘要（@sha256），避免使用 latest 导致不可追溯",
		})
	} else {
		checks = append(checks, scanCheck{
			item: "容器镜像标签检查", category: "镜像安全", severity: "中危", status: "Pass",
			finding: "所有容器镜像均使用固定标签或摘要", suggestion: "继续保持镜像版本固定",
		})
	}
	if len(rootUsers) > 0 {
		sample := rootUsers
		if len(sample) > 5 {
			sample = sample[:5]
		}
		checks = append(checks, scanCheck{
			item: "容器 Root 用户检查", category: "Pod 安全", severity: "中危", status: "Warn",
			finding:    fmt.Sprintf("发现 %d 个 Pod 未设置 runAsNonRoot 或显式使用 root：%s", len(rootUsers), strings.Join(sample, ", ")),
			suggestion: "为 Pod/容器设置 securityContext.runAsNonRoot=true 及非 0 runAsUser",
		})
	} else {
		checks = append(checks, scanCheck{
			item: "容器 Root 用户检查", category: "Pod 安全", severity: "中危", status: "Pass",
			finding: "所有 Pod 均声明使用非 Root 用户运行", suggestion: "继续保持非 Root 运行配置",
		})
	}
	if len(missingLimits) > 0 {
		sample := missingLimits
		if len(sample) > 5 {
			sample = sample[:5]
		}
		checks = append(checks, scanCheck{
			item: "容器资源限制检查", category: "资源配置", severity: "中危", status: "Warn",
			finding:    fmt.Sprintf("发现 %d 个 Pod 的容器缺少 CPU 或内存 limits：%s", len(missingLimits), strings.Join(sample, ", ")),
			suggestion: "为容器设置合理的 resources.limits/requests，避免资源争抢与节点不稳定",
		})
	} else {
		checks = append(checks, scanCheck{
			item: "容器资源限制检查", category: "资源配置", severity: "中危", status: "Pass",
			finding: "所有容器均配置了 CPU 与内存 limits", suggestion: "继续保持资源限制配置",
		})
	}
	policies, err := clients.Kube.NetworkingV1().NetworkPolicies(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		checks = append(checks, scanCheck{
			item: "命名空间网络策略检查", category: "网络安全", severity: "低危", status: "Warn",
			finding: fmt.Sprintf("读取 NetworkPolicy 失败: %v", err), suggestion: "检查凭据是否具有读取 NetworkPolicy 的权限",
		})
	} else {
		covered := map[string]bool{}
		for _, p := range policies.Items {
			covered[p.Namespace] = true
		}
		uncovered := make([]string, 0)
		for ns := range podNamespaces {
			if !covered[ns] {
				uncovered = append(uncovered, ns)
			}
		}
		if len(uncovered) > 0 {
			checks = append(checks, scanCheck{
				item: "命名空间网络策略检查", category: "网络安全", severity: "低危", status: "Warn",
				finding:    fmt.Sprintf("以下存在 Pod 的命名空间未配置 NetworkPolicy：%s", strings.Join(uncovered, ", ")),
				suggestion: "为业务命名空间配置默认拒绝及最小放行的 NetworkPolicy",
			})
		} else {
			checks = append(checks, scanCheck{
				item: "命名空间网络策略检查", category: "网络安全", severity: "低危", status: "Pass",
				finding: "所有存在 Pod 的命名空间均已配置 NetworkPolicy", suggestion: "继续维护网络策略",
			})
		}
	}
	return checks
}

func runSecurityScan(ctx context.Context, conn *sql.DB) (map[string]any, error) {
	clusters, err := listScanClusters(ctx)
	if err != nil {
		return nil, err
	}
	if len(clusters) == 0 {
		return nil, fmt.Errorf("未找到已接入集群，无法执行安全检查")
	}
	now := time.Now().Format("2006-01-02 15:04:05")
	// 先清理已移除集群的检查结果，避免列表中残留早已不存在的集群。
	placeholders := make([]string, 0, len(clusters))
	args := make([]any, 0, len(clusters))
	for _, cluster := range clusters {
		placeholders = append(placeholders, "?")
		args = append(args, cluster)
	}
	if _, err := conn.ExecContext(ctx,
		"DELETE FROM `security_checks` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.target')) NOT IN ("+strings.Join(placeholders, ",")+")",
		args...,
	); err != nil {
		return nil, fmt.Errorf("清理过期检查结果失败: %w", err)
	}
	for _, cluster := range clusters {
		if err := replaceScanChecks(ctx, conn, cluster, scanClusterChecks(ctx, cluster), now); err != nil {
			return nil, fmt.Errorf("写入检查结果失败: %w", err)
		}
	}
	rows, err := conn.QueryContext(ctx, "SELECT data FROM `security_checks`")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	total, pass, warn, fail := 0, 0, 0, 0
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		total++
		switch fmt.Sprint(data["status"]) {
		case "Pass":
			pass++
		case "Warn":
			warn++
		case "Fail":
			fail++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"total": total, "pass": pass, "warn": warn, "fail": fail, "scannedAt": now,
	}, nil
}
