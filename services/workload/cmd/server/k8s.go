package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/pmezard/go-difflib/difflib"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
	"kcloude/kcloude-common/response"
	sigsyaml "sigs.k8s.io/yaml"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
)

func mapString(m map[string]any, key, fallback string) string {
	if v, ok := m[key]; ok && v != nil {
		s := strings.TrimSpace(fmt.Sprint(v))
		if s != "" && s != "<nil>" {
			return s
		}
	}
	return fallback
}

// requestedReplicas 仅在请求体显式给出副本数（数字或纯数字字符串）时返回。
// 列表里的 replicas 是“就绪/期望”展示值（如 "2/3"），编辑表单原样回传时不能被当成扩缩容指令。
func requestedReplicas(body map[string]any) (int, bool) {
	v, has := body["replicas"]
	if !has || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case int64:
		return int(t), true
	case string:
		s := strings.TrimSpace(t)
		if s == "" || strings.Contains(s, "/") {
			return 0, false
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

// desiredReplicas 返回工作负载当前的期望副本数。
func desiredReplicas(v *int32) int {
	if v == nil {
		return 1
	}
	return int(*v)
}

func workloadParams(body map[string]any) (name, namespace, cluster, image string, replicas int, err error) {
	name = mapString(body, "name", "")
	if name == "" {
		return "", "", "", "", 0, fmt.Errorf("资源名称不能为空")
	}
	namespace = mapString(body, "namespace", "default")
	cluster = mapString(body, "cluster", "")
	image = mapString(body, "image", "")
	if image == "" {
		return "", "", "", "", 0, fmt.Errorf("镜像不能为空")
	}
	replicas = 1
	if n, ok := requestedReplicas(body); ok {
		replicas = n
	}
	if replicas < 0 || replicas > 1000 {
		return "", "", "", "", 0, fmt.Errorf("副本数必须在 0 ~ 1000 之间")
	}
	return name, namespace, cluster, image, replicas, nil
}

func mergeWorkloadFields(current, body map[string]any) map[string]any {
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

func actionScope(a *crud.ActionContext) (name, namespace, cluster string) {
	name = mapString(a.Current, "name", "")
	namespace = mapString(a.Current, "namespace", "default")
	cluster = mapString(a.Current, "cluster", "")
	return
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

func resourceText(res corev1.ResourceList, key corev1.ResourceName) string {
	if q, ok := res[key]; ok {
		return q.String()
	}
	return "0"
}

func containerSizePair(c corev1.Container) (string, string) {
	cpuReq := resourceText(c.Resources.Requests, corev1.ResourceCPU)
	cpuLim := resourceText(c.Resources.Limits, corev1.ResourceCPU)
	memReq := resourceText(c.Resources.Requests, corev1.ResourceMemory)
	memLim := resourceText(c.Resources.Limits, corev1.ResourceMemory)
	return cpuReq + " / " + cpuLim, memReq + " / " + memLim
}

func firstContainerImage(podSpec corev1.PodSpec) (string, string, string) {
	if len(podSpec.Containers) == 0 {
		return "-", "0 / 0", "0 / 0"
	}
	c := podSpec.Containers[0]
	cpu, mem := containerSizePair(c)
	return c.Image, cpu, mem
}

func deploymentState(d *appsv1.Deployment, cluster string) map[string]any {
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	status := "Running"
	if desired > 0 && (d.Status.ReadyReplicas < desired || d.Status.UpdatedReplicas < desired) {
		status = "Updating"
	}
	for _, cond := range d.Status.Conditions {
		if cond.Type == appsv1.DeploymentAvailable && cond.Status == corev1.ConditionFalse {
			status = "Degraded"
		}
		if cond.Type == appsv1.DeploymentProgressing && cond.Reason == "ProgressDeadlineExceeded" {
			status = "Degraded"
		}
	}
	updated := formatTime(d.CreationTimestamp.Time)
	for _, cond := range d.Status.Conditions {
		if !cond.LastUpdateTime.IsZero() {
			updated = formatTime(cond.LastUpdateTime.Time)
			break
		}
	}
	image, cpu, mem := firstContainerImage(d.Spec.Template.Spec)
	conditions := make([]map[string]any, 0, len(d.Status.Conditions))
	for _, cond := range d.Status.Conditions {
		conditions = append(conditions, map[string]any{
			"type": string(cond.Type), "status": string(cond.Status), "reason": cond.Reason,
			"message": cond.Message, "lastTransitionTime": formatTime(cond.LastUpdateTime.Time),
		})
	}
	return map[string]any{
		"name":          d.Name,
		"namespace":     d.Namespace,
		"cluster":       cluster,
		"status":        status,
		"replicas":      fmt.Sprintf("%d/%d", d.Status.ReadyReplicas, desired),
		"image":         image,
		"cpu":           cpu,
		"mem":           mem,
		"revision":      deploymentRevisionNumber(d),
		"updated":       updated,
		"readyReplicas": d.Status.ReadyReplicas, "availableReplicas": d.Status.AvailableReplicas,
		"updatedReplicas": d.Status.UpdatedReplicas, "unavailableReplicas": d.Status.UnavailableReplicas,
		"conditions": conditions,
	}
}

func statefulSetState(s *appsv1.StatefulSet, cluster string) map[string]any {
	desired := int32(1)
	if s.Spec.Replicas != nil {
		desired = *s.Spec.Replicas
	}
	status := "Running"
	if s.Status.ReadyReplicas < desired {
		status = "Updating"
	}
	image, _, _ := firstContainerImage(s.Spec.Template.Spec)
	conditions := make([]map[string]any, 0, len(s.Status.Conditions))
	for _, cond := range s.Status.Conditions {
		conditions = append(conditions, map[string]any{
			"type": string(cond.Type), "status": string(cond.Status), "reason": cond.Reason,
			"message": cond.Message, "lastTransitionTime": formatTime(cond.LastTransitionTime.Time),
		})
	}
	return map[string]any{
		"name":          s.Name,
		"namespace":     s.Namespace,
		"cluster":       cluster,
		"status":        status,
		"replicas":      fmt.Sprintf("%d/%d", s.Status.ReadyReplicas, desired),
		"image":         image,
		"updated":       formatTime(s.CreationTimestamp.Time),
		"readyReplicas": s.Status.ReadyReplicas, "currentReplicas": s.Status.CurrentReplicas,
		"updatedReplicas": s.Status.UpdatedReplicas, "conditions": conditions,
	}
}

func daemonSetState(d *appsv1.DaemonSet, cluster string) map[string]any {
	status := "Running"
	if d.Status.NumberReady < d.Status.DesiredNumberScheduled {
		status = "Updating"
	}
	image, _, _ := firstContainerImage(d.Spec.Template.Spec)
	conditions := make([]map[string]any, 0, len(d.Status.Conditions))
	for _, cond := range d.Status.Conditions {
		conditions = append(conditions, map[string]any{
			"type": string(cond.Type), "status": string(cond.Status), "reason": cond.Reason,
			"message": cond.Message, "lastTransitionTime": formatTime(cond.LastTransitionTime.Time),
		})
	}
	return map[string]any{
		"name":       d.Name,
		"namespace":  d.Namespace,
		"cluster":    cluster,
		"status":     status,
		"desired":    d.Status.DesiredNumberScheduled,
		"ready":      d.Status.NumberReady,
		"image":      image,
		"conditions": conditions,
	}
}

func jobState(j *batchv1.Job, cluster string) map[string]any {
	status := "Running"
	if j.Status.Succeeded > 0 {
		status = "Success"
	} else if j.Status.Failed > 0 {
		status = "Failed"
	}
	completions := int32(1)
	if j.Spec.Completions != nil {
		completions = *j.Spec.Completions
	}
	duration := "进行中"
	if j.Status.StartTime != nil && j.Status.CompletionTime != nil {
		duration = j.Status.CompletionTime.Sub(j.Status.StartTime.Time).Round(time.Second).String()
	}
	startedAt := "-"
	if j.Status.StartTime != nil {
		startedAt = formatTime(j.Status.StartTime.Time)
	}
	return map[string]any{
		"name":        j.Name,
		"namespace":   j.Namespace,
		"cluster":     cluster,
		"status":      status,
		"completions": fmt.Sprintf("%d/%d", j.Status.Succeeded, completions),
		"duration":    duration,
		"startedAt":   startedAt,
	}
}

func cronJobState(c *batchv1.CronJob, cluster string) map[string]any {
	status := "Active"
	if c.Spec.Suspend != nil && *c.Spec.Suspend {
		status = "Suspended"
	}
	lastRun := "-"
	if c.Status.LastScheduleTime != nil {
		lastRun = formatTime(c.Status.LastScheduleTime.Time)
	}
	return map[string]any{
		"name":      c.Name,
		"namespace": c.Namespace,
		"cluster":   cluster,
		"status":    status,
		"schedule":  c.Spec.Schedule,
		"lastRun":   lastRun,
		"suspend":   c.Spec.Suspend != nil && *c.Spec.Suspend,
	}
}

func mergeBody(body, state map[string]any) {
	for k, v := range state {
		body[k] = v
	}
}

// ---------- Deployment ----------

func deploymentBeforeCreate(ctx context.Context, body map[string]any) error {
	name, namespace, cluster, image, replicas, err := workloadParams(body)
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if _, err := clients.Kube.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{}); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("命名空间 %s 不存在", namespace)
		}
		return fmt.Errorf("读取命名空间失败: %v", err)
	}
	labels := map[string]string{"app": name}
	rep := int32(replicas)
	podSpec := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: image}}}
	if err := applyWorkloadPodSpec(body, &podSpec, &podSpec.Containers[0], false); err != nil {
		return err
	}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: &rep,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
		},
	}
	if err := applyDeploymentControllerSpec(body, &dep.Spec); err != nil {
		return err
	}
	if _, err := clients.Kube.AppsV1().Deployments(namespace).Create(ctx, dep, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("Deployment %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 Deployment 失败: %v", err)
	}
	got, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		body["name"] = name
		body["namespace"] = namespace
		body["cluster"] = cluster
		body["image"] = image
		body["replicas"] = fmt.Sprintf("0/%d", replicas)
		body["status"] = "Updating"
		body["updated"] = crud.Now()
		return nil
	}
	mergeBody(body, deploymentState(got, cluster))
	return nil
}

func deploymentBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeWorkloadFields(current, body)
	name, namespace, cluster, image, replicas, err := workloadParams(merged)
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 Deployment 失败: %v", err)
	}
	if len(dep.Spec.Template.Spec.Containers) == 0 {
		return fmt.Errorf("Deployment %s 未找到可更新的容器", name)
	}
	// 未显式指定副本数时保持集群中的期望副本，只更新镜像；否则每次保存编辑都会把副本数改成“就绪数”。
	replicas = desiredReplicas(dep.Spec.Replicas)
	if n, ok := requestedReplicas(body); ok {
		replicas = n
	}
	rep := int32(replicas)
	dep.Spec.Replicas = &rep
	dep.Spec.Template.Spec.Containers[0].Image = image
	if err := applyWorkloadPodSpec(body, &dep.Spec.Template.Spec, &dep.Spec.Template.Spec.Containers[0], true); err != nil {
		return err
	}
	if err := applyDeploymentControllerSpec(body, &dep.Spec); err != nil {
		return err
	}
	updated, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 Deployment 失败: %v", err)
	}
	delete(body, "replicas")
	delete(body, "image")
	mergeBody(body, deploymentState(updated, cluster))
	return nil
}

func deploymentBeforeDelete(ctx context.Context, current map[string]any) error {
	name := mapString(current, "name", "")
	namespace := mapString(current, "namespace", "default")
	cluster := mapString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 Deployment 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.AppsV1().Deployments(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 Deployment 失败: %v", err)
	}
	return nil
}

func refreshDeploymentState(ctx context.Context, a *crud.ActionContext) error {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 Deployment 实际状态失败: %v", err)
	}
	mergeBody(a.Current, deploymentState(dep, cluster))
	return nil
}

func kubectlScaleDeployment(ctx context.Context, a *crud.ActionContext, replicas int) error {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 Deployment 失败: %v", err)
	}
	rep := int32(replicas)
	dep.Spec.Replicas = &rep
	if _, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("扩缩容 Deployment 失败: %v", err)
	}
	return refreshDeploymentState(ctx, a)
}

func kubectlRestartDeployment(ctx context.Context, a *crud.ActionContext) error {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 Deployment 失败: %v", err)
	}
	if dep.Spec.Template.Annotations == nil {
		dep.Spec.Template.Annotations = map[string]string{}
	}
	dep.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] = time.Now().Format(time.RFC3339)
	if _, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("滚动重启 Deployment 失败: %v", err)
	}
	return refreshDeploymentState(ctx, a)
}

func kubectlRollbackDeployment(ctx context.Context, a *crud.ActionContext) error {
	name, namespace, cluster := actionScope(a)
	revision, _ := crudIntValue(a.Body["revision"])
	result, err := deploymentRollbackInternal(ctx, cluster, namespace, name, revision, mapString(a.Body, "container", ""))
	if err != nil {
		return err
	}
	if err := refreshDeploymentState(ctx, a); err != nil {
		return err
	}
	if value, ok := result["image"]; ok {
		a.Current["image"] = value
	}
	if value, ok := result["revision"]; ok {
		a.Current["revision"] = value
	}
	return nil
}

func deploymentPauseAction(paused bool) crud.ActionFunc {
	return func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
		name, namespace, cluster := actionScope(a)
		value := paused
		if raw, exists := a.Body["paused"]; exists {
			parsed, ok := raw.(bool)
			if !ok {
				return nil, fmt.Errorf("字段 paused 必须是布尔值")
			}
			value = parsed
		}
		if _, err := deploymentPauseInternal(ctx, cluster, namespace, name, value); err != nil {
			return nil, err
		}
		if err := refreshDeploymentState(ctx, a); err != nil {
			return nil, err
		}
		a.Current["paused"] = value
		return a.Save(ctx)
	}
}

func kubectlSetDeploymentImage(ctx context.Context, a *crud.ActionContext, image string) error {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 Deployment 失败: %v", err)
	}
	if len(dep.Spec.Template.Spec.Containers) == 0 {
		return fmt.Errorf("Deployment %s 未找到可更新的容器", name)
	}
	dep.Spec.Template.Spec.Containers[0].Image = image
	if _, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("更新 Deployment 镜像失败: %v", err)
	}
	return refreshDeploymentState(ctx, a)
}

func deploymentLogsAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Deployment 失败: %v", err)
	}
	selector := ""
	if dep.Spec.Selector != nil && len(dep.Spec.Selector.MatchLabels) > 0 {
		parts := make([]string, 0, len(dep.Spec.Selector.MatchLabels))
		for k, v := range dep.Spec.Selector.MatchLabels {
			parts = append(parts, k+"="+v)
		}
		sort.Strings(parts)
		selector = strings.Join(parts, ",")
	}
	podList, err := clients.Kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, fmt.Errorf("读取 Pod 列表失败: %v", err)
	}
	if len(podList.Items) == 0 {
		return map[string]any{"name": name, "lines": []string{"没有可用的 Pod 实例"}}, nil
	}
	pod := podList.Items[0]
	container := ""
	if len(pod.Spec.Containers) > 0 {
		container = pod.Spec.Containers[0].Name
	}
	lines, err := podLogLines(ctx, clients, namespace, pod.Name, container)
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "pod": pod.Name, "lines": lines}, nil
}

func podLogLines(ctx context.Context, clients *kubeclient.Clients, namespace, podName, container string) ([]string, error) {
	return podLogLinesWithOptions(ctx, clients, namespace, podName, container, nil)
}

func podLogLinesWithOptions(ctx context.Context, clients *kubeclient.Clients, namespace, podName, container string, body map[string]any) ([]string, error) {
	tailLines := 200
	if n, ok := crud.Int(body, "tailLines"); ok {
		if n < 1 || n > 2000 {
			return nil, fmt.Errorf("tailLines 必须在 1 到 2000 之间")
		}
		tailLines = n
	}
	tail := int64(tailLines)
	opts := &corev1.PodLogOptions{TailLines: &tail}
	if container != "" {
		opts.Container = container
	}
	if timestamps, ok := crud.Bool(body, "timestamps"); ok {
		opts.Timestamps = timestamps
	}
	if previous, ok := crud.Bool(body, "previous"); ok {
		opts.Previous = previous
	}
	if since, ok := crud.Int(body, "sinceSeconds"); ok {
		if since < 0 {
			return nil, fmt.Errorf("sinceSeconds 不能为负数")
		}
		if since > 0 {
			seconds := int64(since)
			opts.SinceSeconds = &seconds
		}
	}
	raw, err := clients.Kube.CoreV1().Pods(namespace).GetLogs(podName, opts).DoRaw(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 Pod 日志失败: %v", err)
	}
	text := strings.TrimRight(string(raw), "\n")
	if text == "" {
		return []string{}, nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > tailLines {
		lines = lines[len(lines)-tailLines:]
	}
	return lines, nil
}

// ---------- Pod ----------

func podBeforeDelete(ctx context.Context, current map[string]any) error {
	name := mapString(current, "name", "")
	namespace := mapString(current, "namespace", "default")
	cluster := mapString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 Pod 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.CoreV1().Pods(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 Pod 失败: %v", err)
	}
	return nil
}

func podLogsAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	container := mapString(a.Body, "container", "")
	if container == "" {
		pod, err := clients.Kube.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取 Pod 失败: %v", err)
		}
		if len(pod.Spec.Containers) > 0 {
			container = pod.Spec.Containers[0].Name
		}
	}
	lines, err := podLogLinesWithOptions(ctx, clients, namespace, name, container, a.Body)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"name": name, "pod": name, "container": container, "lines": lines,
		"tailLines": a.Body["tailLines"], "timestamps": a.Body["timestamps"],
		"previous": a.Body["previous"], "sinceSeconds": a.Body["sinceSeconds"],
	}, nil
}

func podEventsAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	events, err := clients.Kube.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{
		FieldSelector: fmt.Sprintf("involvedObject.name=%s,involvedObject.kind=Pod", name),
	})
	if err != nil {
		return nil, fmt.Errorf("读取 Pod 事件失败: %v", err)
	}
	type ev struct {
		ts     time.Time
		typ    string
		reason string
		msg    string
	}
	list := make([]ev, 0, len(events.Items))
	for _, e := range events.Items {
		ts := e.LastTimestamp.Time
		if ts.IsZero() {
			ts = e.EventTime.Time
		}
		if ts.IsZero() {
			ts = e.CreationTimestamp.Time
		}
		list = append(list, ev{ts: ts, typ: e.Type, reason: e.Reason, msg: e.Message})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ts.Before(list[j].ts) })
	lines := make([]string, 0, len(list))
	for _, e := range list {
		lines = append(lines, fmt.Sprintf("%s %s %s %s", formatTime(e.ts), e.typ, e.reason, e.msg))
	}
	if len(lines) == 0 {
		lines = []string{"未找到该 Pod 的事件记录"}
	}
	return map[string]any{"name": name, "lines": lines}, nil
}

func podTerminalAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	pod, err := clients.Kube.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Pod 失败: %v", err)
	}
	if len(pod.Spec.Containers) == 0 {
		return nil, fmt.Errorf("Pod %s 没有可用容器", name)
	}
	container := mapString(a.Body, "container", pod.Spec.Containers[0].Name)
	restClient := clients.Kube.CoreV1().RESTClient()
	execCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req := restClient.Post().
		Resource("pods").
		Name(name).
		Namespace(namespace).
		SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: container,
			Command:   []string{"/bin/sh", "-c", "id; hostname"},
			Stdout:    true,
			Stderr:    true,
		}, scheme.ParameterCodec)
	executor, err := remotecommand.NewSPDYExecutor(clients.RestConfig, "POST", req.URL())
	if err != nil {
		return nil, fmt.Errorf("初始化容器 exec 失败: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if err := executor.StreamWithContext(execCtx, remotecommand.StreamOptions{
		Stdout: &stdout,
		Stderr: &stderr,
	}); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("执行只读命令失败（容器可能缺少 /bin/sh）: %s", msg)
	}
	out := strings.TrimSpace(stdout.String())
	lines := []string{"$ id; hostname（非交互式只读命令）"}
	if out != "" {
		lines = append(lines, strings.Split(out, "\n")...)
	}
	if errMsg := strings.TrimSpace(stderr.String()); errMsg != "" {
		lines = append(lines, strings.Split(errMsg, "\n")...)
	}
	return map[string]any{"pod": name, "container": container, "output": lines, "lines": lines}, nil
}

func podRestartAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	// Kubernetes 中删除受控制器管理的 Pod 即触发重建。
	if err := clients.Kube.CoreV1().Pods(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("重启 Pod 失败: %v", err)
	}
	_ = a.Delete(ctx)
	return map[string]any{"name": name, "restarted": true, "deleted": true}, nil
}

// ---------- StatefulSet / DaemonSet ----------

func statefulSetBeforeCreate(ctx context.Context, body map[string]any) error {
	name, namespace, cluster, image, replicas, err := workloadParams(body)
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	labels := map[string]string{"app": name}
	rep := int32(replicas)
	podSpec := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: image}}}
	if err := applyWorkloadPodSpec(body, &podSpec, &podSpec.Containers[0], false); err != nil {
		return err
	}
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec: appsv1.StatefulSetSpec{
			ServiceName: name,
			Replicas:    &rep,
			Selector:    &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
		},
	}
	if err := applyStatefulSetControllerSpec(body, &sts.Spec); err != nil {
		return err
	}
	if rawStorage := mapString(body, "storage", ""); rawStorage != "" && len(sts.Spec.VolumeClaimTemplates) == 0 {
		parts := strings.Split(rawStorage, "×")
		if len(parts) > 1 {
			rawStorage = parts[0]
		}
		if q, parseErr := resource.ParseQuantity(strings.TrimSpace(rawStorage)); parseErr == nil && q.Sign() > 0 {
			sts.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{
				ObjectMeta: metav1.ObjectMeta{Name: "data"},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: q}},
				},
			}}
		}
	}
	// StatefulSet 依赖与 serviceName 同名的 headless Service 提供稳定的网络标识，缺失时 Pod 无法正常启动。
	if err := ensureStatefulSetHeadlessService(ctx, clients, name, namespace); err != nil {
		return fmt.Errorf("创建 headless Service 失败: %v", err)
	}
	if _, err := clients.Kube.AppsV1().StatefulSets(namespace).Create(ctx, sts, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("StatefulSet %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 StatefulSet 失败: %v", err)
	}
	got, err := clients.Kube.AppsV1().StatefulSets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	mergeBody(body, statefulSetState(got, cluster))
	return nil
}

func statefulSetBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeWorkloadFields(current, body)
	name, namespace, cluster, image, replicas, err := workloadParams(merged)
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	sts, err := clients.Kube.AppsV1().StatefulSets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 StatefulSet 失败: %v", err)
	}
	if len(sts.Spec.Template.Spec.Containers) == 0 {
		return fmt.Errorf("StatefulSet %s 未找到可更新的容器", name)
	}
	// 未显式指定副本数时保持集群中的期望副本，只更新镜像。
	replicas = desiredReplicas(sts.Spec.Replicas)
	if n, ok := requestedReplicas(body); ok {
		replicas = n
	}
	rep := int32(replicas)
	sts.Spec.Replicas = &rep
	sts.Spec.Template.Spec.Containers[0].Image = image
	if err := applyWorkloadPodSpec(body, &sts.Spec.Template.Spec, &sts.Spec.Template.Spec.Containers[0], true); err != nil {
		return err
	}
	if err := applyStatefulSetControllerSpec(body, &sts.Spec); err != nil {
		return err
	}
	updated, err := clients.Kube.AppsV1().StatefulSets(namespace).Update(ctx, sts, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 StatefulSet 失败: %v", err)
	}
	delete(body, "replicas")
	delete(body, "image")
	mergeBody(body, statefulSetState(updated, cluster))
	return nil
}

func statefulSetBeforeDelete(ctx context.Context, current map[string]any) error {
	name := mapString(current, "name", "")
	namespace := mapString(current, "namespace", "default")
	cluster := mapString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 StatefulSet 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.AppsV1().StatefulSets(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 StatefulSet 失败: %v", err)
	}
	// 只清理由平台为该 StatefulSet 创建的 headless Service，用户自己创建的同名 Service 保持不动。
	if svc, err := clients.Kube.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{}); err == nil && svc.Labels[stsHeadlessServiceLabel] == "true" {
		if err := clients.Kube.CoreV1().Services(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			logger.Printf("[workload] 清理 StatefulSet %s 的 headless Service 失败: %v", name, err)
		}
	}
	return nil
}

// stsHeadlessServiceLabel 标记由平台为 StatefulSet 自动创建的 headless Service。
const stsHeadlessServiceLabel = "kcloude.io/managed-statefulset-service"

// ensureStatefulSetHeadlessService 在 Service 不存在时为 StatefulSet 创建治理用的 headless Service；已存在则直接复用。
func ensureStatefulSetHeadlessService(ctx context.Context, clients *kubeclient.Clients, name, namespace string) error {
	if _, err := clients.Kube.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{}); err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    map[string]string{"app": name, stsHeadlessServiceLabel: "true"},
		},
		Spec: corev1.ServiceSpec{
			ClusterIP: corev1.ClusterIPNone,
			Selector:  map[string]string{"app": name},
			Ports:     []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt32(80), Protocol: corev1.ProtocolTCP}},
		},
	}
	if _, err := clients.Kube.CoreV1().Services(namespace).Create(ctx, svc, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}

func scaleStatefulSetAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	n, ok := requestedReplicas(a.Body)
	if !ok {
		return nil, fmt.Errorf("缺少副本数 replicas")
	}
	if n < 0 || n > 1000 {
		return nil, fmt.Errorf("副本数必须在 0 ~ 1000 之间")
	}
	if raw, ok := a.Body["metrics"].(map[string]any); ok {
		a.Current["metrics"] = map[string]any{
			"cpu": metricPercent(raw["cpu"]),
			"mem": metricPercent(raw["mem"]),
			"io":  metricPercent(raw["io"]),
		}
	}
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	sts, err := clients.Kube.AppsV1().StatefulSets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 StatefulSet 失败: %v", err)
	}
	rep := int32(n)
	sts.Spec.Replicas = &rep
	updated, err := clients.Kube.AppsV1().StatefulSets(namespace).Update(ctx, sts, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("扩缩容 StatefulSet 失败: %v", err)
	}
	mergeBody(a.Current, statefulSetState(updated, cluster))
	return a.Save(ctx)
}

func restartStatefulSetAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	sts, err := clients.Kube.AppsV1().StatefulSets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 StatefulSet 失败: %v", err)
	}
	if sts.Spec.Template.Annotations == nil {
		sts.Spec.Template.Annotations = map[string]string{}
	}
	sts.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] = time.Now().Format(time.RFC3339)
	updated, err := clients.Kube.AppsV1().StatefulSets(namespace).Update(ctx, sts, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("重启 StatefulSet 失败: %v", err)
	}
	mergeBody(a.Current, statefulSetState(updated, cluster))
	return a.Save(ctx)
}

func daemonSetBeforeCreate(ctx context.Context, body map[string]any) error {
	name, namespace, cluster, image, _, err := workloadParams(body)
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	labels := map[string]string{"app": name}
	podSpec := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: image}}}
	if err := applyWorkloadPodSpec(body, &podSpec, &podSpec.Containers[0], false); err != nil {
		return err
	}
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
		},
	}
	if err := applyDaemonSetControllerSpec(body, &ds.Spec); err != nil {
		return err
	}
	if _, err := clients.Kube.AppsV1().DaemonSets(namespace).Create(ctx, ds, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("DaemonSet %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 DaemonSet 失败: %v", err)
	}
	got, err := clients.Kube.AppsV1().DaemonSets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	mergeBody(body, daemonSetState(got, cluster))
	return nil
}

func daemonSetBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeWorkloadFields(current, body)
	name, namespace, cluster, image, _, err := workloadParams(merged)
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	ds, err := clients.Kube.AppsV1().DaemonSets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 DaemonSet 失败: %v", err)
	}
	if len(ds.Spec.Template.Spec.Containers) == 0 {
		return fmt.Errorf("DaemonSet %s 未找到可更新的容器", name)
	}
	ds.Spec.Template.Spec.Containers[0].Image = image
	if err := applyWorkloadPodSpec(body, &ds.Spec.Template.Spec, &ds.Spec.Template.Spec.Containers[0], true); err != nil {
		return err
	}
	if err := applyDaemonSetControllerSpec(body, &ds.Spec); err != nil {
		return err
	}
	updated, err := clients.Kube.AppsV1().DaemonSets(namespace).Update(ctx, ds, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 DaemonSet 失败: %v", err)
	}
	delete(body, "image")
	mergeBody(body, daemonSetState(updated, cluster))
	return nil
}

func daemonSetBeforeDelete(ctx context.Context, current map[string]any) error {
	name := mapString(current, "name", "")
	namespace := mapString(current, "namespace", "default")
	cluster := mapString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 DaemonSet 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.AppsV1().DaemonSets(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 DaemonSet 失败: %v", err)
	}
	return nil
}

func restartDaemonSetAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	ds, err := clients.Kube.AppsV1().DaemonSets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 DaemonSet 失败: %v", err)
	}
	if ds.Spec.Template.Annotations == nil {
		ds.Spec.Template.Annotations = map[string]string{}
	}
	ds.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] = time.Now().Format(time.RFC3339)
	updated, err := clients.Kube.AppsV1().DaemonSets(namespace).Update(ctx, ds, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("重启 DaemonSet 失败: %v", err)
	}
	mergeBody(a.Current, daemonSetState(updated, cluster))
	return a.Save(ctx)
}

// ---------- Job / CronJob ----------

// buildJobSpec 构造 Job 的 Pod 模板；command 为空时使用镜像默认的入口命令。
func buildJobSpec(name, image, command string) batchv1.JobSpec {
	container := corev1.Container{Name: "job", Image: image}
	if strings.TrimSpace(command) != "" {
		container.Command = []string{"sh", "-c", strings.TrimSpace(command)}
	}
	labels := map[string]string{"app": name}
	return batchv1.JobSpec{
		Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: labels},
			Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyNever,
				Containers:    []corev1.Container{container},
			},
		},
	}
}

func jobBeforeCreate(ctx context.Context, body map[string]any) error {
	name, namespace, cluster, image, _, err := workloadParams(body)
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	labels := map[string]string{"app": name}
	jobSpec := buildJobSpec(name, image, mapString(body, "command", ""))
	if err := applyWorkloadPodSpec(body, &jobSpec.Template.Spec, &jobSpec.Template.Spec.Containers[0], false); err != nil {
		return err
	}
	if err := applyJobControllerSpec(body, &jobSpec); err != nil {
		return err
	}
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec:       jobSpec,
	}
	if _, err := clients.Kube.BatchV1().Jobs(namespace).Create(ctx, job, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("Job %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 Job 失败: %v", err)
	}
	got, err := clients.Kube.BatchV1().Jobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	mergeBody(body, jobState(got, cluster))
	return nil
}

func jobBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	return fmt.Errorf("Job 创建后不可直接修改，请重新执行或删除后重建")
}

func jobBeforeDelete(ctx context.Context, current map[string]any) error {
	name := mapString(current, "name", "")
	namespace := mapString(current, "namespace", "default")
	cluster := mapString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 Job 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	propagation := metav1.DeletePropagationBackground
	err = clients.Kube.BatchV1().Jobs(namespace).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &propagation})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 Job 失败: %v", err)
	}
	return nil
}

func jobLogsAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	pods, err := clients.Kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + name})
	if err != nil {
		return nil, fmt.Errorf("读取 Job 的 Pod 失败: %v", err)
	}
	if len(pods.Items) == 0 {
		return map[string]any{"name": name, "lines": []string{"该 Job 暂无可用 Pod"}}, nil
	}
	pod := pods.Items[0]
	container := ""
	if len(pod.Spec.Containers) > 0 {
		container = pod.Spec.Containers[0].Name
	}
	lines, err := podLogLines(ctx, clients, namespace, pod.Name, container)
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "pod": pod.Name, "lines": lines}, nil
}

func jobRerunAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	old, err := clients.Kube.BatchV1().Jobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Job 失败: %v", err)
	}
	newName := fmt.Sprintf("%s-rerun-%d", name, time.Now().Unix())
	newJob := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: newName, Namespace: namespace, Labels: map[string]string{"app": name, "rerun-of": name}},
		Spec:       *old.Spec.DeepCopy(),
	}
	created, err := clients.Kube.BatchV1().Jobs(namespace).Create(ctx, newJob, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("重新执行 Job 失败: %v", err)
	}
	// 原 Job 的状态属于它自己，不能被改成“运行中”；只记录最近一次重新执行的 Job 名称。
	a.Current["lastRerunJob"] = newName
	a.Current["lastRerunAt"] = crud.Now()
	if _, err := a.Save(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "newJob": newName, "job": trackGeneratedJob(ctx, a, created, cluster)}, nil
}

// trackGeneratedJob 为平台新建的 Job 写入一条列表记录，使其立即出现在 Job 列表中。
func trackGeneratedJob(ctx context.Context, a *crud.ActionContext, job *batchv1.Job, cluster string) map[string]any {
	row := jobState(job, cluster)
	row["source"] = "k8s"
	if _, err := a.Insert(ctx, "workload_jobs", "name", row); err != nil {
		logger.Printf("[workload] 写入 Job %s 的平台记录失败: %v", job.Name, err)
	} else {
		a.Invalidate(ctx, "workload_jobs")
	}
	return row
}

func cronJobBeforeCreate(ctx context.Context, body map[string]any) error {
	name, namespace, cluster, image, _, err := workloadParams(body)
	if err != nil {
		return err
	}
	schedule := mapString(body, "schedule", "0 * * * *")
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	labels := map[string]string{"app": name}
	jobSpec := buildJobSpec(name, image, mapString(body, "command", ""))
	if err := applyWorkloadPodSpec(body, &jobSpec.Template.Spec, &jobSpec.Template.Spec.Containers[0], false); err != nil {
		return err
	}
	if err := applyJobControllerSpec(body, &jobSpec); err != nil {
		return err
	}
	cj := &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec: batchv1.CronJobSpec{
			Schedule: schedule,
			JobTemplate: batchv1.JobTemplateSpec{
				Spec: jobSpec,
			},
		},
	}
	if err := applyCronJobControllerSpec(body, &cj.Spec); err != nil {
		return err
	}
	if _, err := clients.Kube.BatchV1().CronJobs(namespace).Create(ctx, cj, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("CronJob %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 CronJob 失败: %v", err)
	}
	got, err := clients.Kube.BatchV1().CronJobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	mergeBody(body, cronJobState(got, cluster))
	return nil
}

func cronJobBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeWorkloadFields(current, body)
	name, namespace, cluster, image, _, err := workloadParams(merged)
	if err != nil {
		return err
	}
	schedule := mapString(merged, "schedule", "0 * * * *")
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	cj, err := clients.Kube.BatchV1().CronJobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 CronJob 失败: %v", err)
	}
	cj.Spec.Schedule = schedule
	if len(cj.Spec.JobTemplate.Spec.Template.Spec.Containers) > 0 {
		cj.Spec.JobTemplate.Spec.Template.Spec.Containers[0].Image = image
		if err := applyWorkloadPodSpec(body, &cj.Spec.JobTemplate.Spec.Template.Spec, &cj.Spec.JobTemplate.Spec.Template.Spec.Containers[0], true); err != nil {
			return err
		}
	}
	if err := applyJobControllerSpec(body, &cj.Spec.JobTemplate.Spec); err != nil {
		return err
	}
	if err := applyCronJobControllerSpec(body, &cj.Spec); err != nil {
		return err
	}
	updated, err := clients.Kube.BatchV1().CronJobs(namespace).Update(ctx, cj, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 CronJob 失败: %v", err)
	}
	delete(body, "image")
	delete(body, "schedule")
	mergeBody(body, cronJobState(updated, cluster))
	return nil
}

func cronJobBeforeDelete(ctx context.Context, current map[string]any) error {
	name := mapString(current, "name", "")
	namespace := mapString(current, "namespace", "default")
	cluster := mapString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 CronJob 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	propagation := metav1.DeletePropagationBackground
	err = clients.Kube.BatchV1().CronJobs(namespace).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &propagation})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 CronJob 失败: %v", err)
	}
	return nil
}

func cronJobTriggerAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	cj, err := clients.Kube.BatchV1().CronJobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 CronJob 失败: %v", err)
	}
	jobName := fmt.Sprintf("%s-manual-%d", name, time.Now().Unix())
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName,
			Namespace: namespace,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "batch/v1",
				Kind:       "CronJob",
				Name:       cj.Name,
				UID:        cj.UID,
			}},
			Labels: map[string]string{"app": name, "manual-trigger": "true"},
		},
		Spec: *cj.Spec.JobTemplate.Spec.DeepCopy(),
	}
	if _, err := clients.Kube.BatchV1().Jobs(namespace).Create(ctx, job, metav1.CreateOptions{}); err != nil {
		return nil, fmt.Errorf("触发 CronJob 失败: %v", err)
	}
	a.Current["lastRun"] = crud.Now()
	a.Current["lastManualJob"] = jobName
	if _, err := a.Save(ctx); err != nil {
		return nil, err
	}
	created, _ := clients.Kube.BatchV1().Jobs(namespace).Get(ctx, jobName, metav1.GetOptions{})
	if created != nil {
		trackGeneratedJob(ctx, a, created, cluster)
	}
	return a.Current, nil
}

func cronJobToggleAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	cj, err := clients.Kube.BatchV1().CronJobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 CronJob 失败: %v", err)
	}
	suspend := !(cj.Spec.Suspend != nil && *cj.Spec.Suspend)
	cj.Spec.Suspend = &suspend
	updated, err := clients.Kube.BatchV1().CronJobs(namespace).Update(ctx, cj, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("切换 CronJob 状态失败: %v", err)
	}
	mergeBody(a.Current, cronJobState(updated, cluster))
	return a.Save(ctx)
}

// ---------- Namespace ----------

func listKubeNamespaces(ctx context.Context, cluster string) ([]string, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	list, err := clients.Kube.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取命名空间失败: %v", err)
	}
	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.Name)
	}
	sort.Strings(names)
	return names, nil
}

// applyWorkloadYAML 通过 client-go 解析并 server-side apply 多文档 YAML。
// 先解析并校验全部文档，再逐个应用：任何一份文档不合法都不会触碰集群。
// 非管理员只能应用命名空间级、不可提权的常规资源（集群级资源与 RBAC 等仅管理员可应用）。
func workloadProjectPolicyKind(kind string) bool {
	return strings.EqualFold(strings.TrimSpace(kind), "ResourceQuota") ||
		strings.EqualFold(strings.TrimSpace(kind), "LimitRange")
}

func workloadProjectPolicyGuard(kind, name string, object map[string]any) error {
	if !workloadProjectPolicyKind(kind) {
		return nil
	}
	name = strings.TrimSpace(name)
	if strings.HasPrefix(name, "kcloude-project-") || strings.HasPrefix(name, "kcloude-container-default-") {
		return fmt.Errorf("%s %s 由 Project 配额与默认 LimitRange 控制器管理，请通过项目配额配置修改", kind, name)
	}
	metadata, _ := object["metadata"].(map[string]any)
	if labels, ok := metadata["labels"].(map[string]any); ok {
		if _, exists := labels["kcloude.io/project-id"]; exists {
			return fmt.Errorf("%s %s 由 Project 配额控制器管理，不能通过 YAML 入口修改", kind, name)
		}
		if _, exists := labels["kcloude.io/quota-scope"]; exists {
			return fmt.Errorf("%s %s 由 Project 配额控制器管理，不能通过 YAML 入口修改", kind, name)
		}
	}
	if annotations, ok := metadata["annotations"].(map[string]any); ok {
		if _, exists := annotations["field.cattle.io/resourceQuota"]; exists {
			return fmt.Errorf("%s %s 携带 Project 配额请求注解，不能通过 YAML 入口修改", kind, name)
		}
	}
	return nil
}

func applyWorkloadYAML(ctx context.Context, c *app.RequestContext) {
	ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
	var body struct {
		YAML    string `json:"yaml"`
		Cluster string `json:"cluster"`
		DryRun  bool   `json:"dryRun"`
		Diff    bool   `json:"diff"`
	}
	raw, err := c.Body()
	if err != nil || json.Unmarshal(raw, &body) != nil || strings.TrimSpace(body.YAML) == "" {
		response.Fail(c, http.StatusBadRequest, "请求体必须包含 yaml 内容")
		return
	}
	cluster := strings.TrimSpace(body.Cluster)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "连接集群失败: "+err.Error())
		return
	}
	type manifest struct {
		kind, apiVersion, name, namespace string
		resourceName                      string
		namespaced                        bool
		group, version                    string
		obj                               map[string]any
	}
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(body.YAML), 4096)
	manifests := make([]manifest, 0)
	discoveryCache := map[string][]metav1.APIResource{}
	for {
		var obj map[string]any
		if err := decoder.Decode(&obj); err != nil {
			if err == io.EOF {
				break
			}
			response.Fail(c, http.StatusBadRequest, "解析 YAML 失败: "+err.Error())
			return
		}
		if len(obj) == 0 {
			continue
		}
		kind := strings.TrimSpace(fmt.Sprint(obj["kind"]))
		apiVersion := strings.TrimSpace(fmt.Sprint(obj["apiVersion"]))
		metadata, _ := obj["metadata"].(map[string]any)
		name := strings.TrimSpace(fmt.Sprint(metadata["name"]))
		if name == "" || name == "<nil>" || kind == "" || apiVersion == "" {
			response.Fail(c, http.StatusBadRequest, "YAML 资源缺少 apiVersion/kind/metadata.name")
			return
		}
		namespace := strings.TrimSpace(fmt.Sprint(metadata["namespace"]))
		if namespace == "" || namespace == "<nil>" {
			namespace = "default"
			metadata["namespace"] = namespace
		}
		if isSystemNamespaceValue(namespace) {
			response.Fail(c, http.StatusForbidden, "系统命名空间不允许通过 YAML 导入")
			return
		}
		if err := workloadProjectPolicyGuard(kind, name, obj); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
		group, version := "", apiVersion
		if i := strings.Index(apiVersion, "/"); i >= 0 {
			group, version = apiVersion[:i], apiVersion[i+1:]
		}
		apiResources, cached := discoveryCache[apiVersion]
		if !cached {
			discovery, err := clients.Kube.Discovery().ServerResourcesForGroupVersion(apiVersion)
			if err != nil {
				response.Fail(c, http.StatusBadRequest, fmt.Sprintf("集群不支持 %s: %v", apiVersion, err))
				return
			}
			apiResources = discovery.APIResources
			discoveryCache[apiVersion] = apiResources
		}
		var resourceName string
		namespaced := true
		for _, res := range apiResources {
			if res.Kind == kind && !strings.Contains(res.Name, "/") {
				resourceName = res.Name
				namespaced = res.Namespaced
				break
			}
		}
		if resourceName == "" {
			response.Fail(c, http.StatusBadRequest, fmt.Sprintf("集群不存在资源类型 %s %s", apiVersion, kind))
			return
		}
		delete(obj, "status")
		manifests = append(manifests, manifest{
			kind: kind, apiVersion: apiVersion, name: name, namespace: namespace,
			resourceName: resourceName, namespaced: namespaced, group: group, version: version, obj: obj,
		})
	}
	if len(manifests) == 0 {
		response.Fail(c, http.StatusBadRequest, "YAML 中没有可应用的资源")
		return
	}
	if !middleware.IsAdminRequest(c) {
		for _, m := range manifests {
			if reason := kubeclient.RestrictedManifestReason(m.kind, m.namespaced); reason != "" {
				response.Fail(c, http.StatusForbidden, fmt.Sprintf("拒绝应用 %s %s：%s", m.kind, m.name, reason))
				return
			}
		}
	}
	dryRun := body.DryRun || body.Diff
	applied := 0
	results := make([]string, 0, len(manifests))
	diffResults := make([]map[string]any, 0, len(manifests))
	for _, m := range manifests {
		payload, _ := json.Marshal(m.obj)
		force := true
		options := metav1.PatchOptions{FieldManager: "kcloudde-yaml", Force: &force}
		if dryRun {
			options.DryRun = []string{"All"}
		}
		gvr := schema.GroupVersionResource{Group: m.group, Version: m.version, Resource: m.resourceName}
		var existingObj map[string]any
		var getErr error
		if m.namespaced {
			existing, err := clients.Dynamic.Resource(gvr).Namespace(m.namespace).Get(ctx, m.name, metav1.GetOptions{})
			if err == nil {
				existingObj = existing.Object
			} else if !apierrors.IsNotFound(err) {
				getErr = err
			}
		} else {
			existing, err := clients.Dynamic.Resource(gvr).Get(ctx, m.name, metav1.GetOptions{})
			if err == nil {
				existingObj = existing.Object
			} else if !apierrors.IsNotFound(err) {
				getErr = err
			}
		}
		if getErr != nil {
			response.Fail(c, http.StatusBadGateway, fmt.Sprintf("读取 %s %s 失败: %v", m.kind, m.name, getErr))
			return
		}
		if workloadProjectPolicyKind(m.kind) && existingObj != nil {
			if guardErr := workloadProjectPolicyGuard(m.kind, m.name, existingObj); guardErr != nil {
				response.Fail(c, http.StatusForbidden, guardErr.Error())
				return
			}
		}
		var appliedObj *unstructured.Unstructured
		if m.namespaced {
			appliedObj, err = clients.Dynamic.Resource(gvr).Namespace(m.namespace).Patch(ctx, m.name, types.ApplyPatchType, payload, options)
		} else {
			appliedObj, err = clients.Dynamic.Resource(gvr).Patch(ctx, m.name, types.ApplyPatchType, payload, options)
		}
		if err != nil {
			response.Fail(c, http.StatusBadRequest, fmt.Sprintf("应用 %s %s/%s 失败（其前 %d 个已应用）: %v", m.kind, m.namespace, m.name, applied, err))
			return
		}
		resourceLabel := fmt.Sprintf("%s %s/%s", m.kind, m.namespace, m.name)
		if !m.namespaced {
			resourceLabel = fmt.Sprintf("%s %s", m.kind, m.name)
		}
		if dryRun || body.Diff {
			action := "unchanged"
			diffText := ""
			if existingObj == nil {
				action = "create"
				diffText = yamlDiffText(nil, appliedObj.Object)
			} else {
				action = "update"
				diffText = yamlDiffText(existingObj, appliedObj.Object)
				if diffText == "" {
					action = "unchanged"
				}
			}
			diffResults = append(diffResults, map[string]any{
				"kind": m.kind, "namespace": m.namespace, "name": m.name,
				"action": action, "diff": diffText,
			})
			results = append(results, resourceLabel)
			continue
		}
		applied++
		results = append(results, resourceLabel)
	}
	if dryRun {
		response.OK(c, map[string]any{"dryRun": true, "validated": len(manifests), "resources": results, "results": diffResults})
		return
	}
	if applied == 0 {
		response.Fail(c, http.StatusBadRequest, "YAML 中没有可应用的资源")
		return
	}
	// 触发一次后台同步，让平台列表尽快反映 YAML 导入的真实结果。
	kubeclient.TriggerClusterSync(cluster)
	if applied < len(manifests) {
		response.Fail(c, http.StatusBadRequest, fmt.Sprintf("已应用 %d 个资源，其余 %d 个失败：%s", applied, len(manifests)-applied, strings.Join(results, "、")))
		return
	}
	response.OK(c, map[string]any{"applied": applied, "resources": results})
}

func yamlDiffText(before, after map[string]any) string {
	toYAML := func(value map[string]any) string {
		raw, err := sigsyaml.Marshal(value)
		if err != nil {
			return ""
		}
		return string(raw)
	}
	oldText, newText := toYAML(before), toYAML(after)
	if oldText == newText {
		return ""
	}
	diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A:        difflib.SplitLines(oldText),
		B:        difflib.SplitLines(newText),
		FromFile: "cluster",
		ToFile:   "manifest",
		Context:  3,
	})
	if err != nil {
		return ""
	}
	return diff
}

func isSystemNamespaceValue(namespace string) bool {
	namespace = strings.TrimSpace(namespace)
	return namespace == "local-path-storage" || strings.HasPrefix(namespace, "kube-")
}
