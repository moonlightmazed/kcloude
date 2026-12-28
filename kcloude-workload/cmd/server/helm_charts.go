package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"helm.sh/helm/v3/pkg/chart"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/middleware"
)

const helmDefaultTimeout = 5 * time.Minute

type helmProjectInfo struct {
	ID          uint64           `json:"id"`
	Name        string           `json:"name"`
	Code        string           `json:"code"`
	Cluster     string           `json:"cluster"`
	DisplayName string           `json:"displayName"`
	Conditions  []map[string]any `json:"conditions"`
	Namespaces  []string         `json:"namespaces"`
}

func callAuthInternal(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + path
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("权限服务不可用: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("解析权限服务响应失败: %w", err)
	}
	if resp.StatusCode >= 300 || envelope.Code != 0 {
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("%s", message)
	}
	if out != nil && len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("解析权限服务数据失败: %w", err)
		}
	}
	return nil
}

func fetchHelmProject(ctx context.Context, projectID uint64) (*helmProjectInfo, error) {
	if projectID == 0 {
		return nil, fmt.Errorf("无效的 projectId")
	}
	var info helmProjectInfo
	if err := callAuthInternal(ctx, http.MethodGet, fmt.Sprintf("/internal/projects/%d", projectID), nil, &info); err != nil {
		return nil, err
	}
	if info.ID == 0 {
		info.ID = projectID
	}
	return &info, nil
}

func bindHelmProjectNamespace(ctx context.Context, projectID uint64, cluster, namespace, actor string) error {
	var result struct {
		Project    helmProjectInfo  `json:"project"`
		Conditions []map[string]any `json:"conditions"`
		Namespaces []string         `json:"namespaces"`
	}
	if err := callAuthInternal(ctx, http.MethodPost, fmt.Sprintf("/internal/projects/%d/namespaces/bind", projectID), map[string]any{
		"cluster": cluster, "namespace": namespace, "actor": actor,
	}, &result); err != nil {
		return err
	}
	if helmProjectInitialRolesReady(result.Conditions) {
		return nil
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(time.Second)
		info, err := fetchHelmProject(ctx, projectID)
		if err != nil {
			continue
		}
		if helmProjectInitialRolesReady(info.Conditions) {
			return nil
		}
	}
	return fmt.Errorf("等待 Project %d InitialRolesPopulated 条件超时（30 秒）", projectID)
}

func helmProjectInitialRolesReady(conditions []map[string]any) bool {
	for _, condition := range conditions {
		if mapString(condition, "type", "") == "InitialRolesPopulated" && strings.EqualFold(mapString(condition, "status", ""), "True") {
			return true
		}
	}
	return false
}

func validateHelmNamespace(namespace string) error {
	if namespace == "" {
		return fmt.Errorf("缺少 namespace")
	}
	if strings.HasPrefix(namespace, "kube-") || namespace == "local-path-storage" ||
		strings.HasPrefix(namespace, "kcloude-") || strings.HasPrefix(namespace, "cattle-") {
		return fmt.Errorf("系统命名空间不允许通过 Helm 操作写入")
	}
	return nil
}

func ensureHelmNamespace(ctx context.Context, cluster, namespace string, projectID uint64, actor string) error {
	if err := validateHelmNamespace(namespace); err != nil {
		return err
	}
	var project *helmProjectInfo
	if projectID > 0 {
		info, err := fetchHelmProject(ctx, projectID)
		if err != nil {
			return fmt.Errorf("Project %d 不存在或无效: %w", projectID, err)
		}
		if info.Cluster != "" && info.Cluster != cluster {
			return fmt.Errorf("Project %d 属于集群 %s，与目标集群 %s 不一致", projectID, info.Cluster, cluster)
		}
		project = info
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	if _, getErr := clients.Kube.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{}); apierrors.IsNotFound(getErr) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}
		if project != nil {
			code := project.Code
			if code == "" {
				code = project.Name
			}
			ns.Labels = map[string]string{"field.cattle.io/projectId": code}
			ns.Annotations = map[string]string{"field.cattle.io/projectId": cluster + ":" + code}
		}
		if _, createErr := clients.Kube.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{}); createErr != nil && !apierrors.IsAlreadyExists(createErr) {
			if projectID == 0 {
				return nil
			}
		}
	} else if getErr != nil {
		if projectID == 0 {
			return nil
		}
	}
	if projectID > 0 {
		if actor == "" {
			actor = middleware.ActorFromContext(ctx)
		}
		if actor == "" {
			actor = "system"
		}
		if err := bindHelmProjectNamespace(ctx, projectID, cluster, namespace, actor); err != nil {
			return fmt.Errorf("绑定 Project %d 命名空间 %s 失败: %w", projectID, namespace, err)
		}
	}
	return nil
}

func helmTimeoutFromValue(raw any) (time.Duration, error) {
	if raw == nil {
		return helmDefaultTimeout, nil
	}
	switch value := raw.(type) {
	case string:
		text := strings.TrimSpace(value)
		if text == "" {
			return helmDefaultTimeout, nil
		}
		duration, err := time.ParseDuration(text)
		if err != nil || duration <= 0 {
			return 0, fmt.Errorf("timeout 必须是有效的正时长（例如 5m）")
		}
		return duration, nil
	case float64:
		if value <= 0 {
			return 0, fmt.Errorf("timeout 必须大于 0")
		}
		return time.Duration(value * float64(time.Second)), nil
	case int:
		if value <= 0 {
			return 0, fmt.Errorf("timeout 必须大于 0")
		}
		return time.Duration(value) * time.Second, nil
	case int64:
		if value <= 0 {
			return 0, fmt.Errorf("timeout 必须大于 0")
		}
		return time.Duration(value) * time.Second, nil
	default:
		return 0, fmt.Errorf("timeout 必须是时长字符串或秒数")
	}
}

func helmTimeoutFromBody(body map[string]any) (time.Duration, error) {
	return helmTimeoutFromValue(body["timeout"])
}

func helmBoolOption(body map[string]any, key string, fallback bool) (bool, error) {
	if _, exists := body[key]; !exists || body[key] == nil {
		return fallback, nil
	}
	value, ok := crud.Bool(body, key)
	if !ok {
		return false, fmt.Errorf("字段 %s 必须是布尔值", key)
	}
	return value, nil
}

func helmAnnotationsFromValue(raw any) (map[string]string, error) {
	if raw == nil {
		return map[string]string{}, nil
	}
	values, ok := raw.(map[string]any)
	if !ok {
		if typed, ok := raw.(map[string]string); ok {
			out := map[string]string{}
			for key, value := range typed {
				out[key] = value
			}
			return out, nil
		}
		return nil, fmt.Errorf("annotations 必须是对象")
	}
	out := map[string]string{}
	for key, value := range values {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		out[key] = fmt.Sprint(value)
	}
	return out, nil
}

func helmChartItem(item map[string]any, top map[string]any, fallbackRelease string) (map[string]any, error) {
	chartName := strings.TrimSpace(mapString(item, "chartName", mapString(item, "chart", "")))
	chartURL := strings.TrimSpace(mapString(item, "chartUrl", mapString(item, "chartSource", "")))
	repo := strings.TrimSpace(mapString(item, "repo", mapString(top, "repo", "")))
	if chartURL == "" {
		chartURL = strings.TrimSpace(mapString(top, "chartUrl", mapString(top, "chartSource", "")))
	}
	if repo == "" && chartURL == "" && chartName != "" {
		lower := strings.ToLower(chartName)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "oci://") ||
			strings.HasPrefix(lower, "file://") || strings.HasPrefix(chartName, "/") {
			chartURL = chartName
			chartName = ""
		}
	}
	releaseName := strings.TrimSpace(mapString(item, "releaseName", mapString(item, "release", "")))
	if releaseName == "" {
		releaseName = fallbackRelease
	}
	description := mapString(item, "description", mapString(top, "description", ""))
	values := item["values"]
	if values == nil {
		if _, hasCharts := top["charts"]; !hasCharts {
			values = top["values"]
		}
	}
	annotationsRaw := item["annotations"]
	if annotationsRaw == nil {
		annotationsRaw = top["annotations"]
	}
	annotations, err := helmAnnotationsFromValue(annotationsRaw)
	if err != nil {
		return nil, err
	}
	labelsRaw := item["labels"]
	if labelsRaw == nil {
		labelsRaw = top["labels"]
	}
	labels, err := helmAnnotationsFromValue(labelsRaw)
	if err != nil {
		return nil, fmt.Errorf("labels 必须是对象")
	}
	valuesBody := map[string]any{"values": values}
	if _, _, err := helmValuesFromBody(valuesBody); err != nil {
		return nil, err
	}
	force, err := helmBoolOption(item, "force", false)
	if err != nil {
		return nil, err
	}
	resetValues, err := helmBoolOption(item, "resetValues", false)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"chartName": chartName, "version": strings.TrimSpace(mapString(item, "version", "")),
		"releaseName": releaseName, "description": description, "values": values,
		"annotations": annotations, "labels": labels, "repo": repo, "chartUrl": chartURL,
		"force": force, "resetValues": resetValues,
	}, nil
}

func helmChartsFromBody(body map[string]any, fallbackRelease string) ([]map[string]any, error) {
	if raw, exists := body["charts"]; exists && raw != nil {
		items := make([]map[string]any, 0)
		switch list := raw.(type) {
		case []any:
			for _, entry := range list {
				item, ok := entry.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("charts 数组元素必须是对象")
				}
				items = append(items, item)
			}
		case []map[string]any:
			items = append(items, list...)
		default:
			return nil, fmt.Errorf("charts 必须是数组")
		}
		if len(items) == 0 {
			return nil, fmt.Errorf("charts 至少需要一项")
		}
		out := make([]map[string]any, 0, len(items))
		for _, item := range items {
			normalized, err := helmChartItem(item, body, fallbackRelease)
			if err != nil {
				return nil, err
			}
			out = append(out, normalized)
		}
		return out, nil
	}
	item := map[string]any{}
	for _, key := range []string{"chartName", "chart", "version", "releaseName", "release", "description", "values", "annotations", "labels", "repo", "chartUrl", "chartSource", "force", "resetValues"} {
		if value, exists := body[key]; exists {
			item[key] = value
		}
	}
	normalized, err := helmChartItem(item, body, fallbackRelease)
	if err != nil {
		return nil, err
	}
	return []map[string]any{normalized}, nil
}

func validateHelmChartRequest(chart map[string]any) error {
	repo := mapString(chart, "repo", "")
	chartURL := mapString(chart, "chartUrl", "")
	chartName := mapString(chart, "chartName", "")
	if repo == "" && chartURL == "" {
		return fmt.Errorf("Helm 操作缺少 chart 来源")
	}
	if repo != "" && chartName == "" {
		return fmt.Errorf("选择 Catalog 仓库时必须指定 Chart")
	}
	return nil
}

func helmReleaseLabels(repo string) map[string]string {
	repo = strings.TrimSpace(repo)
	if repo == "" || repo == "-" {
		return nil
	}
	return map[string]string{"catalog.cattle.io/cluster-repo-name": repo}
}

func helmApplyChartAnnotations(chart *chart.Chart, annotations map[string]string) {
	if chart == nil || chart.Metadata == nil || len(annotations) == 0 {
		return
	}
	if chart.Metadata.Annotations == nil {
		chart.Metadata.Annotations = map[string]string{}
	}
	for key, value := range annotations {
		chart.Metadata.Annotations[key] = value
	}
}

func helmGenerateReleaseName(chartName string) string {
	base := strings.ToLower(strings.TrimSpace(chartName))
	if base == "" {
		base = "release"
	}
	var builder strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			builder.WriteRune(r)
		} else if r == '_' || r == '.' {
			builder.WriteRune('-')
		}
	}
	clean := strings.Trim(builder.String(), "-")
	if clean == "" {
		clean = "release"
	}
	if len(clean) > 40 {
		clean = clean[:40]
	}
	return fmt.Sprintf("%s-%d", clean, time.Now().UnixNano()%100000)
}

func helmOperationTimeoutFor(op map[string]any) time.Duration {
	payload, _ := op["payload"].(map[string]any)
	raw := any(nil)
	if payload != nil {
		raw = payload["timeout"]
	}
	if raw == nil {
		raw = op["timeout"]
	}
	timeout, err := helmTimeoutFromValue(raw)
	if err != nil || timeout <= 0 {
		timeout = helmDefaultTimeout
	}
	return timeout + 2*time.Minute
}

func helmAppsListWhere(ctx context.Context, c *app.RequestContext, _ crud.ListQuery) ([]string, []any, error) {
	raw := strings.TrimSpace(string(c.Query("projectId")))
	if raw == "" {
		return nil, nil, nil
	}
	var projectID uint64
	if _, err := fmt.Sscan(raw, &projectID); err != nil || projectID == 0 {
		return nil, nil, fmt.Errorf("无效的 projectId")
	}
	info, err := fetchHelmProject(ctx, projectID)
	if err != nil {
		return nil, nil, fmt.Errorf("Project %d 不存在或无效: %w", projectID, err)
	}
	if info.Cluster == "" {
		return nil, nil, fmt.Errorf("Project %d 缺少所属集群", projectID)
	}
	where := []string{"JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?"}
	args := []any{info.Cluster}
	if len(info.Namespaces) == 0 {
		where = append(where, "1=0")
		return where, args, nil
	}
	placeholders := make([]string, 0, len(info.Namespaces))
	for _, namespace := range info.Namespaces {
		placeholders = append(placeholders, "?")
		args = append(args, namespace)
	}
	where = append(where, "JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) IN ("+strings.Join(placeholders, ",")+")")
	return where, args, nil
}

func helmProjectIDFromBody(body map[string]any) (uint64, error) {
	raw, exists := body["projectId"]
	if !exists || raw == nil || strings.TrimSpace(fmt.Sprint(raw)) == "" {
		return 0, nil
	}
	value, ok := crud.Int(body, "projectId")
	if !ok || value <= 0 {
		return 0, fmt.Errorf("projectId 必须是正整数")
	}
	return uint64(value), nil
}

func helmValidateProjectForCluster(ctx context.Context, projectID uint64, cluster string) error {
	if projectID == 0 {
		return nil
	}
	info, err := fetchHelmProject(ctx, projectID)
	if err != nil {
		return fmt.Errorf("Project %d 不存在或无效: %w", projectID, err)
	}
	if info.Cluster != "" && info.Cluster != cluster {
		return fmt.Errorf("Project %d 属于集群 %s，与目标集群 %s 不一致", projectID, info.Cluster, cluster)
	}
	return nil
}

func helmAuthURL(path string) string {
	return strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + path
}
