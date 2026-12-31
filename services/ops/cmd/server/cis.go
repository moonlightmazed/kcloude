package main

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/robfig/cron/v3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/notifyclient"
	"kcloude/kcloude-common/response"
)

const (
	cisGroup               = "cis.cattle.io"
	cisVersion             = "v1"
	cisOperatorNS          = "cis-operator-system"
	defaultCISChartVersion = "106.9.0+up8.11.0"
	defaultCISChartBaseURL = "https://charts.rancher.io/assets"
	customInspection       = "kcloude-inspection"
	customSecurity         = "kcloude-security"
)

var (
	gvrClusterScans          = schema.GroupVersionResource{Group: cisGroup, Version: cisVersion, Resource: "clusterscans"}
	gvrClusterScanProfiles   = schema.GroupVersionResource{Group: cisGroup, Version: cisVersion, Resource: "clusterscanprofiles"}
	gvrClusterScanReports    = schema.GroupVersionResource{Group: cisGroup, Version: cisVersion, Resource: "clusterscanreports"}
	gvrClusterScanBenchmarks = schema.GroupVersionResource{Group: cisGroup, Version: cisVersion, Resource: "clusterscanbenchmarks"}
)

func isCustomBenchmark(name string) bool {
	return name == customInspection || name == customSecurity
}

func scanProfileResource() *crud.Resource {
	return &crud.Resource{
		Name:           "scan-profiles",
		Table:          "ops_scan_profiles",
		NameField:      "name",
		Search:         []string{"name", "cluster", "benchmarkVersion"},
		Filter:         []string{"cluster", "benchmarkVersion"},
		Sort:           []string{"name", "cluster", "benchmarkVersion"},
		ClusterScoped:  true,
		ClusterField:   "cluster",
		IdentityFields: []string{"cluster", "name"},
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			return validateScanProfileBody(body)
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			merged := cloneRecord(current)
			for k, v := range body {
				merged[k] = v
			}
			return validateScanProfileBody(merged)
		},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			return syncScanProfileToCluster(ctx, body, false)
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			merged := cloneRecord(current)
			for k, v := range body {
				merged[k] = v
			}
			return syncScanProfileToCluster(ctx, merged, false)
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			return deleteScanProfileFromCluster(ctx, current)
		},
	}
}

func validateScanProfileBody(body map[string]any) error {
	if strings.TrimSpace(crud.TextField(body, "name")) == "" {
		return fmt.Errorf("缺少 Profile 名称")
	}
	if strings.TrimSpace(crud.TextField(body, "cluster")) == "" {
		return fmt.Errorf("缺少 cluster")
	}
	if strings.TrimSpace(crud.TextField(body, "benchmarkVersion")) == "" {
		return fmt.Errorf("benchmarkVersion 必填")
	}
	if raw, exists := body["skipTests"]; exists && raw != nil {
		if _, ok := raw.([]any); !ok {
			if _, ok := raw.([]string); !ok {
				return fmt.Errorf("skipTests 必须是字符串数组")
			}
		}
	}
	return nil
}

func syncScanProfileToCluster(ctx context.Context, body map[string]any, allowMissing bool) error {
	cluster := crud.TextField(body, "cluster")
	name := crud.TextField(body, "name")
	benchmark := crud.TextField(body, "benchmarkVersion")
	if isCustomBenchmark(benchmark) {
		return nil
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	skipTests, _ := stringList(body["skipTests"])
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": cisGroup + "/" + cisVersion, "kind": "ClusterScanProfile",
		"metadata": map[string]any{"name": name, "labels": map[string]any{"kcloude.io/managed": "true"}},
		"spec":     map[string]any{"benchmarkVersion": benchmark, "skipTests": skipTests},
	}}
	existing, getErr := clients.Dynamic.Resource(gvrClusterScanProfiles).Get(ctx, name, metav1.GetOptions{})
	if getErr == nil {
		obj.SetResourceVersion(existing.GetResourceVersion())
		_, err = clients.Dynamic.Resource(gvrClusterScanProfiles).Update(ctx, obj, metav1.UpdateOptions{})
	} else {
		_, err = clients.Dynamic.Resource(gvrClusterScanProfiles).Create(ctx, obj, metav1.CreateOptions{})
	}
	if err != nil {
		if allowMissing && strings.Contains(strings.ToLower(err.Error()), "not found") {
			return nil
		}
		if strings.Contains(strings.ToLower(err.Error()), "could not find the requested resource") {
			return &crud.PreconditionFailedError{Message: "CIS Benchmark 组件未安装，请先安装 rancher-cis-benchmark chart"}
		}
		return fmt.Errorf("同步 ClusterScanProfile 失败: %w", err)
	}
	return nil
}

func deleteScanProfileFromCluster(ctx context.Context, current map[string]any) error {
	benchmark := crud.TextField(current, "benchmarkVersion")
	if isCustomBenchmark(benchmark) {
		return nil
	}
	cluster := crud.TextField(current, "cluster")
	name := crud.TextField(current, "name")
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	err = clients.Dynamic.Resource(gvrClusterScanProfiles).Delete(ctx, name, metav1.DeleteOptions{})
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "not found") {
		return fmt.Errorf("删除 ClusterScanProfile 失败: %w", err)
	}
	return nil
}

func clusterScanResource() *crud.Resource {
	return &crud.Resource{
		Name:           "cluster-scans",
		Table:          "ops_cluster_scans",
		NameField:      "name",
		Search:         []string{"name", "cluster", "scanProfileName", "status"},
		Filter:         []string{"cluster", "scanProfileName", "status"},
		Sort:           []string{"name", "cluster", "lastRunTimestamp"},
		ClusterScoped:  true,
		ClusterField:   "cluster",
		IdentityFields: []string{"cluster", "name"},
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			return validateClusterScanBody(ctx, conn, body)
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			merged := cloneRecord(current)
			for k, v := range body {
				merged[k] = v
			}
			return validateClusterScanBody(ctx, conn, merged)
		},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			body["status"] = "Pending"
			body["display"] = map[string]any{"state": "Pending", "message": "扫描已提交", "error": false, "transitioning": true}
			body["conditions"] = []any{}
			body["observedGeneration"] = 1
			body["createdAt"] = crud.Now()
			body["updatedAt"] = crud.Now()
			return syncClusterScanToCluster(ctx, body)
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			merged := cloneRecord(current)
			for k, v := range body {
				merged[k] = v
			}
			gen, _ := crud.Int(current, "generation")
			merged["generation"] = gen + 1
			merged["updatedAt"] = crud.Now()
			for k, v := range merged {
				body[k] = v
			}
			return syncClusterScanToCluster(ctx, merged)
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			return deleteClusterScanFromCluster(ctx, current)
		},
		Actions: map[string]crud.ActionFunc{
			"downloadLatestReport": downloadLatestScanReportAction,
			"downloadAllReports":   downloadAllScanReportsAction,
		},
	}
}

func validateClusterScanBody(ctx context.Context, conn *sql.DB, body map[string]any) error {
	if strings.TrimSpace(crud.TextField(body, "name")) == "" {
		return fmt.Errorf("缺少扫描名称")
	}
	cluster := strings.TrimSpace(crud.TextField(body, "cluster"))
	if cluster == "" {
		return fmt.Errorf("缺少 cluster")
	}
	profileName := strings.TrimSpace(crud.TextField(body, "scanProfileName"))
	if profileName == "" {
		return fmt.Errorf("scanProfileName 必填")
	}
	var count int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `ops_scan_profiles` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND name = ?", cluster, profileName).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("扫描 Profile %s 不存在", profileName)
	}
	if raw, exists := body["scheduledScanConfig"]; exists && raw != nil {
		cfg, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("scheduledScanConfig 必须是对象")
		}
		if cronExpr := strings.TrimSpace(crud.TextField(cfg, "cronSchedule")); cronExpr != "" {
			if _, err := cron.ParseStandard(cronExpr); err != nil {
				return fmt.Errorf("cronSchedule 无效: %v", err)
			}
		}
		if alertRule, ok := cfg["scanAlertRule"].(map[string]any); ok {
			alertOnComplete := boolValue(alertRule["alertOnComplete"])
			alertOnFailure := boolValue(alertRule["alertOnFailure"])
			if (alertOnComplete || alertOnFailure) && !monitoringInstalled(ctx, cluster) {
				return &crud.PreconditionFailedError{Message: "未安装 Monitoring，无法生成 CIS 失败告警规则"}
			}
		}
	}
	return nil
}

func monitoringInstalled(ctx context.Context, cluster string) bool {
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return false
	}
	resources, err := clients.Kube.Discovery().ServerResourcesForGroupVersion("monitoring.coreos.com/v1")
	if err != nil {
		return false
	}
	for _, resource := range resources.APIResources {
		if resource.Name == "prometheusrules" {
			return true
		}
	}
	return false
}

func syncClusterScanToCluster(ctx context.Context, body map[string]any) error {
	cluster := crud.TextField(body, "cluster")
	name := crud.TextField(body, "name")
	profileName := crud.TextField(body, "scanProfileName")
	profile, err := loadScanProfile(ctx, cluster, profileName)
	if err != nil {
		return fmt.Errorf("读取扫描 Profile 失败: %w", err)
	}
	benchmark := crud.TextField(profile, "benchmarkVersion")
	if isCustomBenchmark(benchmark) {
		go runCustomClusterScan(context.Background(), opsDB, cluster, name, benchmark)
		return nil
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	spec := map[string]any{"scanProfileName": profileName}
	if raw, exists := body["scheduledScanConfig"]; exists && raw != nil {
		spec["scheduledScanConfig"] = raw
	}
	if score := strings.TrimSpace(crud.TextField(body, "scoreWarning")); score != "" {
		spec["scoreWarning"] = score
	}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": cisGroup + "/" + cisVersion, "kind": "ClusterScan",
		"metadata": map[string]any{"name": name, "labels": map[string]any{"kcloude.io/managed": "true"}},
		"spec":     spec,
	}}
	existing, getErr := clients.Dynamic.Resource(gvrClusterScans).Get(ctx, name, metav1.GetOptions{})
	if getErr == nil {
		obj.SetResourceVersion(existing.GetResourceVersion())
		_, err = clients.Dynamic.Resource(gvrClusterScans).Update(ctx, obj, metav1.UpdateOptions{})
	} else {
		_, err = clients.Dynamic.Resource(gvrClusterScans).Create(ctx, obj, metav1.CreateOptions{})
	}
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "could not find the requested resource") || strings.Contains(strings.ToLower(err.Error()), "not found") {
			return &crud.PreconditionFailedError{Message: "CIS Benchmark 组件未安装，请先安装 rancher-cis-benchmark chart"}
		}
		return fmt.Errorf("同步 ClusterScan 失败: %w", err)
	}
	return nil
}

func deleteClusterScanFromCluster(ctx context.Context, current map[string]any) error {
	cluster := crud.TextField(current, "cluster")
	name := crud.TextField(current, "name")
	profile, _ := loadScanProfile(ctx, cluster, crud.TextField(current, "scanProfileName"))
	if isCustomBenchmark(crud.TextField(profile, "benchmarkVersion")) {
		return nil
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	err = clients.Dynamic.Resource(gvrClusterScans).Delete(ctx, name, metav1.DeleteOptions{})
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "not found") {
		return fmt.Errorf("删除 ClusterScan 失败: %w", err)
	}
	return nil
}

func loadScanProfile(ctx context.Context, cluster, name string) (map[string]any, error) {
	var raw []byte
	if err := opsDB.QueryRowContext(ctx, "SELECT data FROM `ops_scan_profiles` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND name = ? ORDER BY id LIMIT 1", cluster, name).Scan(&raw); err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func scanReportResource() *crud.Resource {
	return &crud.Resource{
		Name:           "scan-reports",
		Table:          "ops_scan_reports",
		NameField:      "name",
		Search:         []string{"name", "cluster", "scan", "benchmarkVersion"},
		Filter:         []string{"cluster", "scan", "benchmarkVersion"},
		Sort:           []string{"name", "cluster", "lastRunTimestamp"},
		ClusterScoped:  true,
		ClusterField:   "cluster",
		IdentityFields: []string{"cluster", "name"},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			return fmt.Errorf("扫描报告由扫描任务生成，不允许手工创建")
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			return fmt.Errorf("扫描报告不允许修改")
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			return fmt.Errorf("扫描报告不允许手工删除")
		},
	}
}

func runCustomClusterScan(ctx context.Context, conn *sql.DB, cluster, scanName, benchmark string) {
	start := time.Now()
	results := make([]map[string]any, 0)
	if benchmark == customInspection {
		for _, item := range collectInspectionItems(ctx, cluster) {
			status := "pass"
			switch item.status {
			case "failed":
				status = "fail"
			case "warning":
				status = "warn"
			}
			results = append(results, map[string]any{
				"id": item.scope, "status": status, "severity": "medium", "node": cluster, "description": item.detail,
			})
		}
	} else {
		results = collectCustomSecurityResults(ctx, cluster)
	}
	summary := map[string]int{"total": len(results), "pass": 0, "fail": 0, "skip": 0, "warn": 0, "notApplicable": 0}
	for _, item := range results {
		switch fmt.Sprint(item["status"]) {
		case "pass":
			summary["pass"]++
		case "fail":
			summary["fail"]++
		case "warn":
			summary["warn"]++
		case "skip":
			summary["skip"]++
		default:
			summary["notApplicable"]++
		}
	}
	reportJSON, _ := json.Marshal(map[string]any{"summary": summary, "results": results, "benchmark": benchmark, "scan": scanName})
	reportName := fmt.Sprintf("%s-%s", scanName, time.Now().UTC().Format("20060102T150405Z"))
	report := map[string]any{
		"name": reportName, "cluster": cluster, "scan": scanName, "benchmarkVersion": benchmark,
		"lastRunTimestamp": time.Now().UTC().Format(time.RFC3339), "reportJSON": string(reportJSON), "summary": summary,
	}
	raw, _ := json.Marshal(report)
	_, _ = conn.ExecContext(ctx, "INSERT INTO `ops_scan_reports` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)", reportName, raw)
	scan, err := loadClusterScan(ctx, conn, cluster, scanName)
	if err == nil {
		scan["status"] = "Complete"
		scan["display"] = map[string]any{"state": "Complete", "message": fmt.Sprintf("扫描完成，耗时 %s", time.Since(start).Round(time.Second)), "error": false, "transitioning": false}
		scan["lastRunTimestamp"] = report["lastRunTimestamp"]
		scan["summary"] = summary
		scan["conditions"] = []any{map[string]any{"type": "Complete", "status": "True", "reason": "ScanCompleted", "message": "自定义 Benchmark 扫描完成"}}
		scan["observedGeneration"] = scan["generation"]
		scan["updatedAt"] = crud.Now()
		_ = updatePlatformRecord(ctx, conn, "ops_cluster_scans", uint64Value(scan["_id"]), scan)
	}
	if opsCache != nil {
		opsCache.Bump(ctx, "kcloudde:crud:ops_cluster_scans:ver")
		opsCache.Bump(ctx, "kcloudde:crud:ops_scan_reports:ver")
	}
}

func uint64Value(v any) uint64 {
	switch t := v.(type) {
	case uint64:
		return t
	case int64:
		return uint64(t)
	case float64:
		return uint64(t)
	case int:
		return uint64(t)
	default:
		n, _ := crud.Int(map[string]any{"v": v}, "v")
		return uint64(n)
	}
}

func loadClusterScan(ctx context.Context, conn *sql.DB, cluster, name string) (map[string]any, error) {
	var id uint64
	var raw []byte
	if err := conn.QueryRowContext(ctx, "SELECT id, data FROM `ops_cluster_scans` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND name = ? ORDER BY id LIMIT 1", cluster, name).Scan(&id, &raw); err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	data["_id"] = id
	return data, nil
}

func collectCustomSecurityResults(ctx context.Context, cluster string) []map[string]any {
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return []map[string]any{{"id": "connectivity", "status": "fail", "severity": "high", "node": cluster, "description": "连接集群失败: " + err.Error()}}
	}
	pods, err := clients.Kube.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return []map[string]any{{"id": "connectivity", "status": "fail", "severity": "high", "node": cluster, "description": "读取 Pod 失败: " + err.Error()}}
	}
	privileged, latestImages, rootUsers, missingLimits := 0, 0, 0, 0
	podNamespaces := map[string]bool{}
	for _, pod := range pods.Items {
		if strings.HasPrefix(pod.Namespace, "kube-") {
			continue
		}
		podNamespaces[pod.Namespace] = true
		unsafe := pod.Spec.HostNetwork || pod.Spec.HostPID || pod.Spec.HostIPC
		podNonRoot := pod.Spec.SecurityContext != nil && pod.Spec.SecurityContext.RunAsNonRoot != nil && *pod.Spec.SecurityContext.RunAsNonRoot
		podRootRisk, limitRisk := false, false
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
				latestImages++
			}
		}
		if unsafe {
			privileged++
		}
		if podRootRisk {
			rootUsers++
		}
		if limitRisk {
			missingLimits++
		}
	}
	status := func(count int) string {
		if count > 0 {
			return "warn"
		}
		return "pass"
	}
	results := []map[string]any{
		{"id": "connectivity", "status": "pass", "severity": "high", "node": cluster, "description": "集群连通性正常"},
		{"id": "privileged", "status": status(privileged), "severity": "high", "node": cluster, "description": fmt.Sprintf("特权容器或共享宿主机命名空间 Pod %d 个", privileged)},
		{"id": "latest-images", "status": status(latestImages), "severity": "medium", "node": cluster, "description": fmt.Sprintf("使用 latest 或未固定标签镜像的容器 %d 个", latestImages)},
		{"id": "root-user", "status": status(rootUsers), "severity": "medium", "node": cluster, "description": fmt.Sprintf("未声明非 Root 运行的 Pod %d 个", rootUsers)},
		{"id": "resource-limits", "status": status(missingLimits), "severity": "medium", "node": cluster, "description": fmt.Sprintf("缺少 CPU/内存 limits 的 Pod %d 个", missingLimits)},
	}
	policies, err := clients.Kube.NetworkingV1().NetworkPolicies(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		results = append(results, map[string]any{"id": "network-policy", "status": "warn", "severity": "low", "node": cluster, "description": "读取 NetworkPolicy 失败: " + err.Error()})
	} else {
		covered := map[string]bool{}
		for _, p := range policies.Items {
			covered[p.Namespace] = true
		}
		uncovered := 0
		for ns := range podNamespaces {
			if !covered[ns] {
				uncovered++
			}
		}
		results = append(results, map[string]any{"id": "network-policy", "status": status(uncovered), "severity": "low", "node": cluster, "description": fmt.Sprintf("未配置 NetworkPolicy 的命名空间 %d 个", uncovered)})
	}
	return results
}

func downloadLatestScanReportAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	cluster := crud.TextField(a.Current, "cluster")
	scanName := crud.TextField(a.Current, "name")
	report, err := latestScanReport(ctx, a.DB, cluster, scanName)
	if err != nil {
		return nil, err
	}
	content := crud.TextField(report, "reportJSON")
	return map[string]any{
		"filename": fmt.Sprintf("%s-latest-report.json", sanitizeKubeName(scanName)),
		"content":  content, "contentType": "application/json",
	}, nil
}

func downloadAllScanReportsAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	cluster := crud.TextField(a.Current, "cluster")
	scanName := crud.TextField(a.Current, "name")
	reports, err := allScanReports(ctx, a.DB, cluster, scanName)
	if err != nil {
		return nil, err
	}
	if len(reports) == 0 {
		return nil, fmt.Errorf("该扫描尚无报告")
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, report := range reports {
		name := crud.TextField(report, "name") + ".json"
		w, err := zw.Create(name)
		if err != nil {
			continue
		}
		_, _ = w.Write([]byte(crud.TextField(report, "reportJSON")))
	}
	_ = zw.Close()
	return map[string]any{
		"filename":      fmt.Sprintf("%s-reports.zip", sanitizeKubeName(scanName)),
		"contentBase64": base64.StdEncoding.EncodeToString(buf.Bytes()),
		"contentType":   "application/zip",
	}, nil
}

func latestScanReport(ctx context.Context, conn *sql.DB, cluster, scanName string) (map[string]any, error) {
	reports, err := allScanReports(ctx, conn, cluster, scanName)
	if err != nil {
		return nil, err
	}
	if len(reports) == 0 {
		return nil, fmt.Errorf("该扫描尚无报告")
	}
	return reports[0], nil
}

func allScanReports(ctx context.Context, conn *sql.DB, cluster, scanName string) ([]map[string]any, error) {
	rows, err := conn.QueryContext(ctx, "SELECT data FROM `ops_scan_reports` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.scan')) = ? ORDER BY id DESC", cluster, scanName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) == nil {
			out = append(out, data)
		}
	}
	return out, nil
}

func syncClusterScans(ctx context.Context, conn *sql.DB) {
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `ops_cluster_scans` ORDER BY id")
	if err != nil {
		return
	}
	type scanItem struct {
		id   uint64
		data map[string]any
	}
	items := make([]scanItem, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) == nil {
			items = append(items, scanItem{id: id, data: data})
		}
	}
	_ = rows.Close()
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		cluster := crud.TextField(item.data, "cluster")
		name := crud.TextField(item.data, "name")
		profile, _ := loadScanProfile(ctx, cluster, crud.TextField(item.data, "scanProfileName"))
		if isCustomBenchmark(crud.TextField(profile, "benchmarkVersion")) {
			continue
		}
		clients, err := kubeclient.ClientsForCluster(ctx, cluster)
		if err != nil {
			continue
		}
		obj, err := clients.Dynamic.Resource(gvrClusterScans).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			continue
		}
		status, _ := obj.Object["status"].(map[string]any)
		if status != nil {
			oldStatus := crud.TextField(item.data, "status")
			if display, ok := status["display"].(map[string]any); ok {
				item.data["display"] = display
			}
			if value := crud.TextField(status, "lastRunTimestamp"); value != "" {
				item.data["lastRunTimestamp"] = value
			}
			if summary, ok := status["summary"].(map[string]any); ok {
				item.data["summary"] = summary
			}
			if conditions, ok := status["conditions"].([]any); ok {
				item.data["conditions"] = conditions
			}
			if value := crud.TextField(status, "NextScanAt"); value != "" {
				item.data["nextScanAt"] = value
			}
			if observed, ok := crud.Int(status, "observedGeneration"); ok {
				item.data["observedGeneration"] = observed
			}
			if display, ok := status["display"].(map[string]any); ok {
				if state := crud.TextField(display, "state"); state != "" {
					item.data["status"] = state
				}
			}
			item.data["updatedAt"] = crud.Now()
			_ = updatePlatformRecord(ctx, conn, "ops_cluster_scans", item.id, item.data)
			newStatus := crud.TextField(item.data, "status")
			if (strings.EqualFold(newStatus, "Failed") || strings.EqualFold(newStatus, "Error")) && !strings.EqualFold(oldStatus, newStatus) {
				message := crud.TextField(item.data, "display")
				if display, ok := item.data["display"].(map[string]any); ok {
					if m := crud.TextField(display, "message"); m != "" {
						message = m
					}
				}
				notifyCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				if notifyErr := notifyclient.Send(notifyCtx, notifyclient.Event{
					Title: "集群 CIS 扫描失败", Content: "集群 " + cluster + " 扫描 " + name + " 失败：" + message,
					Component: "cis", Severity: "critical", Cluster: cluster,
					EventID: "scan-failed:" + cluster + ":" + name + ":" + crud.TextField(item.data, "lastRunTimestamp"),
				}); notifyErr != nil {
					logger.Printf("[ops] 发送扫描失败通知失败: %v", notifyErr)
				}
				cancel()
			}
		}
		reports, err := clients.Dynamic.Resource(gvrClusterScanReports).List(ctx, metav1.ListOptions{})
		if err == nil {
			kept := map[string]bool{}
			for i := range reports.Items {
				report := &reports.Items[i]
				owned := false
				for _, owner := range report.GetOwnerReferences() {
					if owner.Kind == "ClusterScan" && owner.Name == name {
						owned = true
						break
					}
				}
				if !owned && !strings.HasPrefix(report.GetName(), "scan-report-"+name+"-") {
					continue
				}
				kept[report.GetName()] = true
				spec, _ := report.Object["spec"].(map[string]any)
				reportData := map[string]any{
					"name": report.GetName(), "cluster": cluster, "scan": name,
					"benchmarkVersion": crud.TextField(spec, "benchmarkVersion"),
					"lastRunTimestamp": crud.TextField(spec, "lastRunTimestamp"),
					"reportJSON":       crud.TextField(spec, "reportJSON"),
				}
				raw, _ := json.Marshal(reportData)
				_, _ = conn.ExecContext(ctx, "INSERT INTO `ops_scan_reports` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)", report.GetName(), raw)
			}
			rows, err := conn.QueryContext(ctx, "SELECT name FROM `ops_scan_reports` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.scan')) = ?", cluster, name)
			if err == nil {
				stale := make([]string, 0)
				for rows.Next() {
					var reportName string
					if rows.Scan(&reportName) == nil && !kept[reportName] {
						stale = append(stale, reportName)
					}
				}
				_ = rows.Close()
				for _, reportName := range stale {
					_, _ = conn.ExecContext(ctx, "DELETE FROM `ops_scan_reports` WHERE name = ?", reportName)
				}
			}
		}
	}
	if opsCache != nil {
		opsCache.Bump(ctx, "kcloudde:crud:ops_cluster_scans:ver")
		opsCache.Bump(ctx, "kcloudde:crud:ops_scan_reports:ver")
	}
}

func startClusterScanSyncLoop(conn *sql.DB) {
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			syncClusterScans(ctx, conn)
			cancel()
		}
	}()
}

func scanBenchmarksHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		cluster := strings.TrimSpace(string(c.Query("cluster")))
		out := make([]map[string]any, 0)
		if cluster != "" {
			if clients, err := kubeclient.ClientsForCluster(ctx, cluster); err == nil {
				if list, err := clients.Dynamic.Resource(gvrClusterScanBenchmarks).List(ctx, metav1.ListOptions{}); err == nil {
					for i := range list.Items {
						item := &list.Items[i]
						spec, _ := item.Object["spec"].(map[string]any)
						out = append(out, map[string]any{
							"name": item.GetName(), "cluster": cluster, "custom": false,
							"clusterProvider":      crud.TextField(spec, "clusterProvider"),
							"minKubernetesVersion": crud.TextField(spec, "minKubernetesVersion"),
							"maxKubernetesVersion": crud.TextField(spec, "maxKubernetesVersion"),
						})
					}
				}
			}
		}
		rows, err := conn.QueryContext(ctx, "SELECT data FROM `ops_scan_benchmarks` ORDER BY id")
		if err == nil {
			for rows.Next() {
				var raw []byte
				if err := rows.Scan(&raw); err != nil {
					continue
				}
				data := map[string]any{}
				if json.Unmarshal(raw, &data) == nil {
					data["custom"] = true
					out = append(out, data)
				}
			}
			_ = rows.Close()
		}
		sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]["name"]) < fmt.Sprint(out[j]["name"]) })
		response.OK(c, out)
	}
}

func scanBenchmarkCustomHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body := map[string]any{}
		if raw, err := c.Body(); err != nil || json.Unmarshal(raw, &body) != nil {
			response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
			return
		}
		name := strings.TrimSpace(crud.TextField(body, "name"))
		provider := strings.TrimSpace(crud.TextField(body, "provider"))
		if name == "" || (provider != customInspection && provider != customSecurity) {
			response.Fail(c, http.StatusBadRequest, "name 必填，provider 必须是 kcloude-inspection 或 kcloude-security")
			return
		}
		record := map[string]any{"name": name, "provider": provider, "builtin": false, "description": crud.TextField(body, "description")}
		raw, _ := json.Marshal(record)
		if _, err := conn.ExecContext(ctx, "INSERT INTO `ops_scan_benchmarks` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)", name, raw); err != nil {
			response.Fail(c, http.StatusInternalServerError, "保存自定义 Benchmark 失败")
			return
		}
		response.Created(c, record)
	}
}

func ensureBuiltinScanBenchmarks(ctx context.Context, conn *sql.DB) error {
	for _, item := range []map[string]any{
		{"name": customInspection, "provider": customInspection, "builtin": true, "description": "Kcloude 巡检（节点、Pod、Deployment、PVC 等 6 项）"},
		{"name": customSecurity, "provider": customSecurity, "builtin": true, "description": "Kcloude 安全扫描（连通性、特权、镜像、Root、资源限制、网络策略 6 项）"},
	} {
		name := crud.TextField(item, "name")
		var count int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `ops_scan_benchmarks` WHERE name = ?", name).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		raw, _ := json.Marshal(item)
		if _, err := conn.ExecContext(ctx, "INSERT INTO `ops_scan_benchmarks` (name, data) VALUES (?, ?)", name, raw); err != nil {
			return err
		}
	}
	return nil
}

func notifyBackupStalled(ctx context.Context, cluster, name, message string) {
	notifyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := notifyclient.Send(notifyCtx, notifyclient.Event{
		Title: "备份任务失败（Stalled）", Content: "备份 " + name + " 进入 Stalled：" + message,
		Component: "backup", Severity: "critical", Cluster: cluster,
		EventID: "backup-stalled:" + name + ":" + message,
	}); err != nil {
		logger.Printf("[ops] 发送备份失败通知失败: %v", err)
	}
}
