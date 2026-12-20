package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	kubeclient "kcloude/kcloude-common/k8s"
)

var podMetricsGVR = schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "pods"}

func parseHPATarget(current map[string]any) (kind, name string) {
	raw := strings.TrimSpace(fmt.Sprint(current["target"]))
	if raw == "" || raw == "<nil>" {
		return "", ""
	}
	parts := strings.SplitN(raw, "/", 2)
	if len(parts) != 2 {
		return "", ""
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
}

func selectorString(selector *metav1.LabelSelector) string {
	if selector == nil || len(selector.MatchLabels) == 0 {
		return ""
	}
	parts := make([]string, 0, len(selector.MatchLabels))
	for k, v := range selector.MatchLabels {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ",")
}

// collectHPAMetric 通过 metrics-server 读取目标 Deployment 的 CPU/内存平均使用率。
// IO 指标暂无标准来源，返回 false 时调用方沿用策略中保存的值。
func collectHPAMetric(ctx context.Context, current map[string]any, metricType string) (float64, bool) {
	var wantCPU bool
	switch {
	case strings.Contains(metricType, "CPU"):
		wantCPU = true
	case strings.Contains(metricType, "内存") || strings.Contains(strings.ToLower(metricType), "mem"):
		wantCPU = false
	default:
		return 0, false
	}
	kind, targetName := parseHPATarget(current)
	if !strings.EqualFold(kind, "Deployment") || targetName == "" {
		return 0, false
	}
	namespace := strings.TrimSpace(fmt.Sprint(current["namespace"]))
	if namespace == "" || namespace == "<nil>" {
		namespace = "default"
	}
	cluster := strings.TrimSpace(fmt.Sprint(current["cluster"]))
	if cluster == "<nil>" {
		cluster = ""
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return 0, false
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, targetName, metav1.GetOptions{})
	if err != nil {
		return 0, false
	}
	selector := selectorString(dep.Spec.Selector)
	if selector == "" {
		return 0, false
	}
	pods, err := clients.Kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil || len(pods.Items) == 0 {
		return 0, false
	}
	metricsList, err := clients.Dynamic.Resource(podMetricsGVR).Namespace(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil || len(metricsList.Items) == 0 {
		return 0, false
	}

	var totalUsage, podRequest, podLimit float64
	// 每个 Pod 的平均请求/限制（按 deployment 模板容器合计）。
	reqRes := corev1.ResourceCPU
	if !wantCPU {
		reqRes = corev1.ResourceMemory
	}
	for _, c := range dep.Spec.Template.Spec.Containers {
		if q, ok := c.Resources.Requests[reqRes]; ok {
			podRequest += float64(q.MilliValue())
		}
		if q, ok := c.Resources.Limits[reqRes]; ok {
			podLimit += float64(q.MilliValue())
		}
	}
	if podRequest <= 0 {
		podRequest = podLimit
	}
	if podRequest <= 0 {
		return 0, false
	}
	podCount := 0
	for _, item := range metricsList.Items {
		containers, ok := item.Object["containers"].([]any)
		if !ok {
			continue
		}
		podCount++
		for _, raw := range containers {
			c, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			usage, ok := c["usage"].(map[string]any)
			if !ok {
				continue
			}
			key := "cpu"
			if !wantCPU {
				key = "memory"
			}
			if rawQty, ok := usage[key].(string); ok {
				if q, err := resource.ParseQuantity(rawQty); err == nil {
					totalUsage += float64(q.MilliValue())
				}
			}
		}
	}
	if podCount == 0 {
		return 0, false
	}
	totalRequest := podRequest * float64(podCount)
	if totalRequest <= 0 {
		return 0, false
	}
	percent := totalUsage / totalRequest * 100
	if percent < 0 {
		percent = 0
	}
	if percent > 1000 {
		percent = 1000
	}
	// 保留一位小数。
	return float64(int(percent*10+0.5)) / 10, true
}

func applyHPAScale(ctx context.Context, current map[string]any, replicas int) error {
	kind, targetName := parseHPATarget(current)
	if !strings.EqualFold(kind, "Deployment") || targetName == "" {
		return nil
	}
	namespace := strings.TrimSpace(fmt.Sprint(current["namespace"]))
	if namespace == "" || namespace == "<nil>" {
		namespace = "default"
	}
	cluster := strings.TrimSpace(fmt.Sprint(current["cluster"]))
	if cluster == "<nil>" {
		cluster = ""
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, targetName, metav1.GetOptions{})
	if err != nil {
		return err
	}
	rep := int32(replicas)
	dep.Spec.Replicas = &rep
	if _, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{}); err != nil {
		return err
	}
	return nil
}

// ---------- ConfigMap / Secret ----------

func fieldText(m map[string]any, key, fallback string) string {
	if v, ok := m[key]; ok && v != nil {
		s := strings.TrimSpace(fmt.Sprint(v))
		if s != "" && s != "<nil>" {
			return s
		}
	}
	return fallback
}

func stringDataFromBody(v any) map[string]string {
	out := map[string]string{}
	m, ok := v.(map[string]any)
	if !ok {
		return out
	}
	for k, val := range m {
		out[k] = fmt.Sprint(val)
	}
	return out
}

func configMapBeforeCreate(ctx context.Context, body map[string]any) error {
	name := fieldText(body, "name", "")
	namespace := fieldText(body, "namespace", "default")
	cluster := fieldText(body, "cluster", "")
	if name == "" {
		return fmt.Errorf("ConfigMap 名称不能为空")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Data:       stringDataFromBody(body["data"]),
	}
	if _, err := clients.Kube.CoreV1().ConfigMaps(namespace).Create(ctx, cm, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("ConfigMap %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 ConfigMap 失败: %v", err)
	}
	got, err := clients.Kube.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	body["name"] = got.Name
	body["namespace"] = got.Namespace
	body["cluster"] = cluster
	body["keys"] = len(got.Data) + len(got.BinaryData)
	body["usedBy"] = fieldText(body, "usedBy", "-")
	body["updated"] = time.Now().Format("2006-01-02 15:04:05")
	return nil
}

func configMapBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeConfigFields(current, body)
	name := fieldText(merged, "name", "")
	namespace := fieldText(merged, "namespace", "default")
	cluster := fieldText(merged, "cluster", "")
	if name == "" {
		return fmt.Errorf("ConfigMap 名称不能为空")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	cm, err := clients.Kube.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 ConfigMap 失败: %v", err)
	}
	if dataRaw, ok := merged["data"]; ok {
		cm.Data = stringDataFromBody(dataRaw)
		cm.BinaryData = nil
	}
	updated, err := clients.Kube.CoreV1().ConfigMaps(namespace).Update(ctx, cm, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 ConfigMap 失败: %v", err)
	}
	body["name"] = updated.Name
	body["namespace"] = updated.Namespace
	body["cluster"] = cluster
	body["keys"] = len(updated.Data) + len(updated.BinaryData)
	body["updated"] = time.Now().Format("2006-01-02 15:04:05")
	return nil
}

func configMapBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldText(current, "name", "")
	namespace := fieldText(current, "namespace", "default")
	cluster := fieldText(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 ConfigMap 名称")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.CoreV1().ConfigMaps(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 ConfigMap 失败: %v", err)
	}
	return nil
}

func secretBeforeCreate(ctx context.Context, body map[string]any) error {
	name := fieldText(body, "name", "")
	namespace := fieldText(body, "namespace", "default")
	cluster := fieldText(body, "cluster", "")
	if name == "" {
		return fmt.Errorf("Secret 名称不能为空")
	}
	secretType := fieldText(body, "type", "Opaque")
	data := map[string][]byte{}
	for k, v := range stringDataFromBody(body["data"]) {
		data[k] = []byte(v)
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Type:       corev1.SecretType(secretType),
		Data:       data,
	}
	if _, err := clients.Kube.CoreV1().Secrets(namespace).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("Secret %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 Secret 失败: %v", err)
	}
	got, err := clients.Kube.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	body["name"] = got.Name
	body["namespace"] = got.Namespace
	body["cluster"] = cluster
	body["type"] = string(got.Type)
	body["keys"] = len(got.Data)
	body["expires"] = fieldText(body, "expires", "-")
	body["updated"] = time.Now().Format("2006-01-02 15:04:05")
	delete(body, "data")
	delete(body, "stringData")
	return nil
}

func secretBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeConfigFields(current, body)
	name := fieldText(merged, "name", "")
	namespace := fieldText(merged, "namespace", "default")
	cluster := fieldText(merged, "cluster", "")
	if name == "" {
		return fmt.Errorf("Secret 名称不能为空")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	sec, err := clients.Kube.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 Secret 失败: %v", err)
	}
	if rawType, ok := body["type"].(string); ok && strings.TrimSpace(rawType) != "" && rawType != string(sec.Type) {
		return fmt.Errorf("Secret 类型创建后不可修改")
	}
	if dataRaw, ok := body["data"]; ok {
		data := map[string][]byte{}
		for k, v := range stringDataFromBody(dataRaw) {
			data[k] = []byte(v)
		}
		sec.Data = data
	}
	if stringDataRaw, ok := body["stringData"].(map[string]any); ok {
		if sec.StringData == nil {
			sec.StringData = map[string]string{}
		}
		for k, v := range stringDataRaw {
			sec.StringData[k] = fmt.Sprint(v)
		}
	}
	updated, err := clients.Kube.CoreV1().Secrets(namespace).Update(ctx, sec, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 Secret 失败: %v", err)
	}
	body["name"] = updated.Name
	body["namespace"] = updated.Namespace
	body["cluster"] = cluster
	body["type"] = string(updated.Type)
	body["keys"] = len(updated.Data)
	body["updated"] = time.Now().Format("2006-01-02 15:04:05")
	delete(body, "data")
	delete(body, "stringData")
	return nil
}

func hpaBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeConfigFields(current, body)
	minV, _ := crudInt(merged["min"])
	maxV, _ := crudInt(merged["max"])
	currentV, _ := crudInt(merged["current"])
	if minV < 1 || maxV < minV || currentV < 0 || currentV > maxV {
		return fmt.Errorf("HPA 副本范围无效：要求 1 <= min <= current <= max")
	}
	target := fieldText(merged, "target", "")
	parts := strings.SplitN(target, "/", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return fmt.Errorf("目标负载格式应为 Kind/Name，例如 Deployment/app")
	}
	if cluster := fieldText(merged, "cluster", ""); cluster != "" {
		if clients, err := kubeclient.ClientsForCluster(ctx, cluster); err == nil {
			namespace := fieldText(merged, "namespace", "default")
			if strings.EqualFold(parts[0], "Deployment") {
				if _, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, strings.TrimSpace(parts[1]), metav1.GetOptions{}); err != nil {
					return fmt.Errorf("目标 Deployment 不存在: %s/%s", namespace, parts[1])
				}
			}
		}
	}
	delete(body, "metrics")
	return nil
}

func mergeConfigFields(current, body map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range current {
		out[k] = v
	}
	for k, v := range body {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

func crudInt(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case int64:
		return int(t), true
	case string:
		var n int
		_, err := fmt.Sscanf(strings.TrimSpace(t), "%d", &n)
		return n, err == nil
	}
	return 0, false
}

func secretBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldText(current, "name", "")
	namespace := fieldText(current, "namespace", "default")
	cluster := fieldText(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 Secret 名称")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.CoreV1().Secrets(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 Secret 失败: %v", err)
	}
	return nil
}
