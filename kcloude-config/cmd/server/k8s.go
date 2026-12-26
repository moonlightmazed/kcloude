package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"time"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"kcloude/kcloude-common/crud"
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
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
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
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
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

func binaryDataFromBody(v any) (map[string][]byte, error) {
	out := map[string][]byte{}
	if v == nil {
		return out, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("binaryData 必须是 JSON 对象")
	}
	for key, raw := range m {
		text := ""
		if raw != nil {
			text = strings.TrimSpace(fmt.Sprint(raw))
		}
		decoded, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return nil, fmt.Errorf("binaryData[%s] 不是合法 Base64: %v", key, err)
		}
		out[key] = decoded
	}
	return out, nil
}

func boolFromBody(raw any) (bool, error) {
	switch value := raw.(type) {
	case bool:
		return value, nil
	case string:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "1", "yes":
			return true, nil
		case "false", "0", "no", "":
			return false, nil
		}
	case float64:
		if value == 1 {
			return true, nil
		}
		if value == 0 {
			return false, nil
		}
	}
	return false, fmt.Errorf("必须是布尔值")
}

func configMapImmutableGuard(immutable bool, body map[string]any) error {
	if !immutable {
		return nil
	}
	if _, ok := body["data"]; ok {
		return fmt.Errorf("ConfigMap 已设为 immutable，不能修改 data")
	}
	if _, ok := body["binaryData"]; ok {
		return fmt.Errorf("ConfigMap 已设为 immutable，不能修改 binaryData")
	}
	if raw, ok := body["immutable"]; ok {
		value, err := boolFromBody(raw)
		if err != nil {
			return fmt.Errorf("immutable %v", err)
		}
		if !value {
			return fmt.Errorf("ConfigMap 的 immutable 字段为 true 后不能改回 false")
		}
	}
	return nil
}

func secretImmutableGuard(immutable bool, body map[string]any) error {
	if !immutable {
		return nil
	}
	if _, ok := body["data"]; ok {
		return fmt.Errorf("Secret 已设为 immutable，不能修改 data")
	}
	if _, ok := body["stringData"]; ok {
		return fmt.Errorf("Secret 已设为 immutable，不能修改 stringData")
	}
	if raw, ok := body["immutable"]; ok {
		value, err := boolFromBody(raw)
		if err != nil {
			return fmt.Errorf("immutable %v", err)
		}
		if !value {
			return fmt.Errorf("Secret 的 immutable 字段为 true 后不能改回 false")
		}
	}
	return nil
}

func configMapBeforeCreate(ctx context.Context, body map[string]any) error {
	name := fieldText(body, "name", "")
	namespace := fieldText(body, "namespace", "default")
	cluster := fieldText(body, "cluster", "")
	if name == "" {
		return fmt.Errorf("ConfigMap 名称不能为空")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Data:       stringDataFromBody(body["data"]),
	}
	binaryData, err := binaryDataFromBody(body["binaryData"])
	if err != nil {
		return err
	}
	cm.BinaryData = binaryData
	if raw, ok := body["immutable"]; ok {
		immutable, err := boolFromBody(raw)
		if err != nil {
			return fmt.Errorf("immutable %v", err)
		}
		cm.Immutable = &immutable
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
	body["binaryKeyCount"] = len(got.BinaryData)
	body["immutable"] = got.Immutable != nil && *got.Immutable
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
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	cm, err := clients.Kube.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 ConfigMap 失败: %v", err)
	}
	if err := configMapImmutableGuard(cm.Immutable != nil && *cm.Immutable, body); err != nil {
		return err
	}
	if dataRaw, ok := body["data"]; ok {
		// 只有请求体明确携带 data 才改写内容：编辑表单原样回传其他字段时，不能把集群里的数据替换成平台保存的旧副本。
		// 改写前把平台保存的上一版本留作快照，供“版本对比”使用。
		if currentData, has := current["data"].(map[string]any); has && len(currentData) > 0 {
			body["previous"] = currentData
		}
		cm.Data = stringDataFromBody(dataRaw)
	}
	if binaryRaw, ok := body["binaryData"]; ok {
		binaryData, err := binaryDataFromBody(binaryRaw)
		if err != nil {
			return err
		}
		cm.BinaryData = binaryData
	}
	if raw, ok := body["immutable"]; ok {
		immutable, err := boolFromBody(raw)
		if err != nil {
			return fmt.Errorf("immutable %v", err)
		}
		cm.Immutable = &immutable
	}
	updated, err := clients.Kube.CoreV1().ConfigMaps(namespace).Update(ctx, cm, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 ConfigMap 失败: %v", err)
	}
	body["name"] = updated.Name
	body["namespace"] = updated.Namespace
	body["cluster"] = cluster
	body["keys"] = len(updated.Data) + len(updated.BinaryData)
	body["binaryKeyCount"] = len(updated.BinaryData)
	body["immutable"] = updated.Immutable != nil && *updated.Immutable
	body["updated"] = time.Now().Format("2006-01-02 15:04:05")
	// 保存集群中的最新内容（接口响应会隐藏），作为下一次编辑的版本快照来源。
	body["data"] = updated.Data
	return nil
}

// configMapDataAction 返回 ConfigMap 在集群中的真实键值内容（只读动作）。
func configMapDataAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := fieldText(a.Current, "name", "")
	namespace := fieldText(a.Current, "namespace", "default")
	cluster := fieldText(a.Current, "cluster", "")
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	cm, err := clients.Kube.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 ConfigMap 失败: %v", err)
	}
	binaryKeys := make([]string, 0, len(cm.BinaryData))
	binaryData := map[string]string{}
	for key := range cm.BinaryData {
		binaryKeys = append(binaryKeys, key)
		binaryData[key] = base64.StdEncoding.EncodeToString(cm.BinaryData[key])
	}
	sort.Strings(binaryKeys)
	return map[string]any{
		"name":         cm.Name,
		"namespace":    cm.Namespace,
		"cluster":      cluster,
		"values":       cm.Data,
		"binaryKeys":   binaryKeys,
		"binaryValues": binaryData,
		"immutable":    cm.Immutable != nil && *cm.Immutable,
	}, nil
}

// secretValuesAction 返回 Secret 的键与解码后的值。读取明文属于敏感操作，该动作不在只读白名单内。
func secretValuesAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := fieldText(a.Current, "name", "")
	namespace := fieldText(a.Current, "namespace", "default")
	cluster := fieldText(a.Current, "cluster", "")
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	sec, err := clients.Kube.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Secret 失败: %v", err)
	}
	values := map[string]string{}
	for key, val := range sec.Data {
		values[key] = string(val)
	}
	for key, val := range sec.StringData {
		values[key] = val
	}
	return map[string]any{
		"name": sec.Name, "namespace": sec.Namespace, "cluster": cluster,
		"type": string(sec.Type), "values": values,
		"immutable": sec.Immutable != nil && *sec.Immutable,
	}, nil
}

func configMapBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldText(current, "name", "")
	namespace := fieldText(current, "namespace", "default")
	cluster := fieldText(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 ConfigMap 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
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
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Type:       corev1.SecretType(secretType),
		Data:       data,
	}
	if raw, ok := body["immutable"]; ok {
		immutable, err := boolFromBody(raw)
		if err != nil {
			return fmt.Errorf("immutable %v", err)
		}
		secret.Immutable = &immutable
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
	body["immutable"] = got.Immutable != nil && *got.Immutable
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
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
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
	if err := secretImmutableGuard(sec.Immutable != nil && *sec.Immutable, body); err != nil {
		return err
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
	if raw, ok := body["immutable"]; ok {
		immutable, err := boolFromBody(raw)
		if err != nil {
			return fmt.Errorf("immutable %v", err)
		}
		sec.Immutable = &immutable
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
	body["immutable"] = updated.Immutable != nil && *updated.Immutable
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
		if clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster); err == nil {
			namespace := fieldText(merged, "namespace", "default")
			if strings.EqualFold(parts[0], "Deployment") {
				if _, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, strings.TrimSpace(parts[1]), metav1.GetOptions{}); err != nil {
					return fmt.Errorf("目标 Deployment 不存在: %s/%s", namespace, parts[1])
				}
			}
		}
	}
	if rawMetrics, ok := merged["metrics"].([]any); ok {
		// 指标是 HPA 策略的核心内容：此前这里直接丢弃 metrics，导致保存后策略永远没有指标。
		normalized := make([]any, 0, len(rawMetrics))
		for _, item := range rawMetrics {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			metricType := strings.TrimSpace(fieldText(m, "type", ""))
			if metricType == "" {
				continue
			}
			threshold := floatOf(m["threshold"])
			if threshold <= 0 || threshold > 100 {
				return fmt.Errorf("指标 %s 的阈值必须在 1 ~ 100 之间", metricType)
			}
			target := intOf(m["target"])
			if target < minV || target > maxV {
				return fmt.Errorf("指标 %s 的目标副本 %d 必须在 %d ~ %d 之间", metricType, target, minV, maxV)
			}
			normalized = append(normalized, m)
		}
		if len(normalized) == 0 {
			return fmt.Errorf("至少配置一个扩缩容指标")
		}
		body["metrics"] = normalized
	}
	if err := applyNativeHPA(ctx, merged, fieldText(body, "name", fieldText(current, "name", ""))); err != nil {
		return err
	}
	return nil
}

// applyNativeHPA keeps an autoscaling/v2 HorizontalPodAutoscaler as the
// Kubernetes source of truth. Kcloude's custom evaluate action remains an
// explicit enhancement and does not replace Kubernetes controller status.
func applyNativeHPA(ctx context.Context, merged map[string]any, name string) error {
	cluster := fieldText(merged, "cluster", "")
	namespace := fieldText(merged, "namespace", "default")
	if cluster == "" || name == "" {
		return nil
	}
	minV, _ := crudInt(merged["min"])
	maxV, _ := crudInt(merged["max"])
	if minV < 1 || maxV < minV {
		return fmt.Errorf("HPA 副本范围无效")
	}
	kind, targetName := parseHPATarget(merged)
	if kind == "" || targetName == "" {
		return fmt.Errorf("目标负载格式应为 Kind/Name")
	}
	minReplicas := int32(minV)
	maxReplicas := int32(maxV)
	desired := &autoscalingv2.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: namespace,
			Labels: map[string]string{"kcloude.io/managed": "true", "kcloude.io/hpa-mode": fieldText(merged, "mode", "native")},
		},
		Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{Kind: kind, Name: targetName, APIVersion: hpaTargetAPIVersion(kind)},
			MinReplicas:    &minReplicas, MaxReplicas: maxReplicas,
		},
	}
	metrics := make([]autoscalingv2.MetricSpec, 0)
	for _, raw := range toAnySlice(merged["metrics"]) {
		metric, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		metricType := strings.TrimSpace(fieldText(metric, "type", ""))
		threshold := int32(floatOf(metric["threshold"]))
		if threshold <= 0 || threshold > 100 {
			continue
		}
		switch {
		case strings.Contains(strings.ToLower(metricType), "cpu"):
			metrics = append(metrics, autoscalingv2.MetricSpec{
				Type: autoscalingv2.ResourceMetricSourceType,
				Resource: &autoscalingv2.ResourceMetricSource{
					Name: corev1.ResourceCPU,
					Target: autoscalingv2.MetricTarget{
						Type: autoscalingv2.UtilizationMetricType, AverageUtilization: &threshold,
					},
				},
			})
		case strings.Contains(strings.ToLower(metricType), "mem") || strings.Contains(metricType, "内存"):
			metrics = append(metrics, autoscalingv2.MetricSpec{
				Type: autoscalingv2.ResourceMetricSourceType,
				Resource: &autoscalingv2.ResourceMetricSource{
					Name: corev1.ResourceMemory,
					Target: autoscalingv2.MetricTarget{
						Type: autoscalingv2.UtilizationMetricType, AverageUtilization: &threshold,
					},
				},
			})
		}
	}
	if len(metrics) > 0 {
		desired.Spec.Metrics = metrics
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	client := clients.Kube.AutoscalingV2().HorizontalPodAutoscalers(namespace)
	existing, err := client.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = client.Create(ctx, desired, metav1.CreateOptions{})
		if err != nil {
			return fmt.Errorf("创建原生 HPA 失败: %v", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取原生 HPA 失败: %v", err)
	}
	existing.Spec = desired.Spec
	existing.Labels = desired.Labels
	if _, err := client.Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("更新原生 HPA 失败: %v", err)
	}
	return nil
}

func hpaTargetAPIVersion(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "deployment", "statefulset", "daemonset", "replicaset":
		return "apps/v1"
	case "replicationcontroller":
		return "v1"
	default:
		return "apps/v1"
	}
}

func toAnySlice(value any) []any {
	switch list := value.(type) {
	case []any:
		return list
	case []map[string]any:
		out := make([]any, len(list))
		for i := range list {
			out[i] = list[i]
		}
		return out
	default:
		return nil
	}
}

// liveTargetReplicas 返回 HPA 目标 Deployment 在集群中的当前期望副本数。
func liveTargetReplicas(ctx context.Context, current map[string]any) (int, bool) {
	kind, targetName := parseHPATarget(current)
	if !strings.EqualFold(kind, "Deployment") || targetName == "" {
		return 0, false
	}
	namespace := fieldText(current, "namespace", "default")
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, fieldText(current, "cluster", ""))
	if err != nil {
		return 0, false
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, targetName, metav1.GetOptions{})
	if err != nil {
		return 0, false
	}
	if dep.Spec.Replicas == nil {
		return 1, true
	}
	return int(*dep.Spec.Replicas), true
}

// deleteKubeHPA 删除从集群同步而来的 HPA 对象；平台自定义策略没有对应对象时直接返回。
func deleteKubeHPA(ctx context.Context, current map[string]any) error {
	name := fieldText(current, "name", "")
	namespace := fieldText(current, "namespace", "default")
	cluster := fieldText(current, "cluster", "")
	if cluster == "" {
		return nil
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.AutoscalingV2().HorizontalPodAutoscalers(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 HPA 失败: %v", err)
	}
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
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.CoreV1().Secrets(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 Secret 失败: %v", err)
	}
	return nil
}
