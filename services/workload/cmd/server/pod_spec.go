package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// applyWorkloadPodSpec merges structured Kcloude workload-form fields into a
// Kubernetes PodTemplate. When updateOnly is true, only keys explicitly present
// in body are changed; cluster-side probes/env/resources are never cleared just
// because the edit form omitted them.
func applyWorkloadPodSpec(body map[string]any, pod *corev1.PodSpec, container *corev1.Container, updateOnly bool) error {
	if pod == nil || container == nil {
		return fmt.Errorf("Pod 模板不可用")
	}
	if value, ok := body["image"].(string); ok && strings.TrimSpace(value) != "" {
		container.Image = strings.TrimSpace(value)
	}
	if raw, exists := body["containerName"]; exists {
		container.Name = workloadText(raw)
	}
	if container.Name == "" {
		container.Name = "app"
	}
	if raw, exists := body["imagePullPolicy"]; exists {
		policy := corev1.PullPolicy(workloadText(raw))
		switch policy {
		case "", corev1.PullAlways, corev1.PullIfNotPresent, corev1.PullNever:
			container.ImagePullPolicy = policy
		default:
			return fmt.Errorf("不支持的镜像拉取策略: %s", policy)
		}
	}
	if raw, exists := body["command"]; exists {
		if err := applyWorkloadCommand(container, raw); err != nil {
			return err
		}
	}
	if raw, exists := body["args"]; exists {
		args, err := decodeStringList(raw)
		if err != nil {
			return fmt.Errorf("args 必须是字符串数组: %w", err)
		}
		container.Args = args
	}
	if raw, exists := body["resources"]; exists {
		if raw == nil {
			container.Resources = corev1.ResourceRequirements{}
		} else {
			resources, err := decodeWorkloadValue[corev1.ResourceRequirements](raw)
			if err != nil {
				return fmt.Errorf("resources 格式无效: %w", err)
			}
			if err := validateResourceRequirements(resources); err != nil {
				return err
			}
			container.Resources = resources
		}
	}
	if err := applyWorkloadResourceFields(body, container); err != nil {
		return err
	}
	if raw, exists := body["env"]; exists {
		if raw == nil {
			container.Env = nil
		} else {
			env, err := decodeWorkloadValue[[]corev1.EnvVar](raw)
			if err != nil {
				return fmt.Errorf("env 格式无效: %w", err)
			}
			container.Env = env
		}
	}
	if raw, exists := body["envFrom"]; exists {
		if raw == nil {
			container.EnvFrom = nil
		} else {
			envFrom, err := decodeWorkloadValue[[]corev1.EnvFromSource](raw)
			if err != nil {
				return fmt.Errorf("envFrom 格式无效: %w", err)
			}
			container.EnvFrom = envFrom
		}
	}
	if raw, exists := body["ports"]; exists {
		if raw == nil {
			container.Ports = nil
		} else {
			ports, err := decodeWorkloadValue[[]corev1.ContainerPort](raw)
			if err != nil {
				return fmt.Errorf("ports 格式无效: %w", err)
			}
			container.Ports = ports
		}
	}
	if raw, exists := body["volumeMounts"]; exists {
		if raw == nil {
			container.VolumeMounts = nil
		} else {
			mounts, err := decodeWorkloadValue[[]corev1.VolumeMount](raw)
			if err != nil {
				return fmt.Errorf("volumeMounts 格式无效: %w", err)
			}
			container.VolumeMounts = mounts
		}
	}
	for _, field := range []struct {
		key    string
		target **corev1.Probe
	}{
		{"livenessProbe", &container.LivenessProbe},
		{"readinessProbe", &container.ReadinessProbe},
		{"startupProbe", &container.StartupProbe},
	} {
		if raw, exists := body[field.key]; exists {
			if raw == nil {
				*field.target = nil
				continue
			}
			probe, err := decodeWorkloadValue[corev1.Probe](raw)
			if err != nil {
				return fmt.Errorf("%s 格式无效: %w", field.key, err)
			}
			*field.target = &probe
		}
	}
	if raw, exists := body["securityContext"]; exists {
		if raw == nil {
			container.SecurityContext = nil
		} else {
			securityContext, err := decodeWorkloadValue[corev1.SecurityContext](raw)
			if err != nil {
				return fmt.Errorf("securityContext 格式无效: %w", err)
			}
			container.SecurityContext = &securityContext
		}
	}

	if raw, exists := body["serviceAccountName"]; exists {
		pod.ServiceAccountName = workloadText(raw)
	}
	if raw, exists := body["initContainers"]; exists {
		if raw == nil {
			pod.InitContainers = nil
		} else {
			initContainers, err := decodeWorkloadValue[[]corev1.Container](raw)
			if err != nil {
				return fmt.Errorf("initContainers 格式无效: %w", err)
			}
			pod.InitContainers = initContainers
		}
	}
	if raw, exists := body["nodeSelector"]; exists {
		if raw == nil {
			pod.NodeSelector = nil
		} else {
			selector, err := decodeWorkloadValue[map[string]string](raw)
			if err != nil {
				return fmt.Errorf("nodeSelector 格式无效: %w", err)
			}
			pod.NodeSelector = selector
		}
	}
	if raw, exists := body["tolerations"]; exists {
		if raw == nil {
			pod.Tolerations = nil
		} else {
			tolerations, err := decodeWorkloadValue[[]corev1.Toleration](raw)
			if err != nil {
				return fmt.Errorf("tolerations 格式无效: %w", err)
			}
			pod.Tolerations = tolerations
		}
	}
	if raw, exists := body["affinity"]; exists {
		if raw == nil {
			pod.Affinity = nil
		} else {
			affinity, err := decodeWorkloadValue[corev1.Affinity](raw)
			if err != nil {
				return fmt.Errorf("affinity 格式无效: %w", err)
			}
			pod.Affinity = &affinity
		}
	}
	if raw, exists := body["podSecurityContext"]; exists {
		if raw == nil {
			pod.SecurityContext = nil
		} else {
			securityContext, err := decodeWorkloadValue[corev1.PodSecurityContext](raw)
			if err != nil {
				return fmt.Errorf("podSecurityContext 格式无效: %w", err)
			}
			pod.SecurityContext = &securityContext
		}
	}
	if raw, exists := body["imagePullSecrets"]; exists {
		if raw == nil {
			pod.ImagePullSecrets = nil
		} else {
			secrets, err := decodeWorkloadValue[[]corev1.LocalObjectReference](raw)
			if err != nil {
				return fmt.Errorf("imagePullSecrets 格式无效: %w", err)
			}
			pod.ImagePullSecrets = secrets
		}
	}
	if raw, exists := body["volumes"]; exists {
		if raw == nil {
			pod.Volumes = nil
		} else {
			volumes, err := decodeWorkloadValue[[]corev1.Volume](raw)
			if err != nil {
				return fmt.Errorf("volumes 格式无效: %w", err)
			}
			pod.Volumes = volumes
		}
	}
	if raw, exists := body["terminationGraceSec"]; exists {
		if raw == nil {
			pod.TerminationGracePeriodSeconds = nil
		} else {
			seconds, err := workloadInteger(raw)
			if err != nil || seconds < 0 {
				return fmt.Errorf("terminationGraceSec 必须是非负整数")
			}
			pod.TerminationGracePeriodSeconds = &seconds
		}
	}
	if raw, exists := body["priorityClassName"]; exists {
		pod.PriorityClassName = workloadText(raw)
	}
	if raw, exists := body["containers"]; exists {
		if raw == nil {
			return fmt.Errorf("containers 不能为空")
		}
		list, err := decodeWorkloadValue[[]corev1.Container](raw)
		if err != nil {
			return fmt.Errorf("containers 格式无效: %w", err)
		}
		if len(list) == 0 {
			return fmt.Errorf("containers 至少需要包含一个容器")
		}
		mainCopy := *container
		mainIndex := -1
		seen := map[string]bool{}
		for i := range list {
			name := strings.TrimSpace(list[i].Name)
			if name == "" {
				return fmt.Errorf("containers[%d] 缺少 name", i)
			}
			if seen[name] {
				return fmt.Errorf("containers 中容器名 %s 重复", name)
			}
			seen[name] = true
			if name == mainCopy.Name {
				mainIndex = i
			}
		}
		if mainIndex < 0 {
			if seen[mainCopy.Name] {
				return fmt.Errorf("容器名 %s 重复", mainCopy.Name)
			}
			list = append([]corev1.Container{mainCopy}, list...)
		} else {
			list[mainIndex] = mainCopy
		}
		for i := range list {
			if strings.TrimSpace(list[i].Image) == "" {
				return fmt.Errorf("容器 %s 缺少镜像地址", list[i].Name)
			}
		}
		pod.Containers = list
	}
	if err := validateWorkloadPlatform(pod); err != nil {
		return err
	}
	_ = updateOnly
	return nil
}

func validateWorkloadPlatform(pod *corev1.PodSpec) error {
	osValue := strings.ToLower(strings.TrimSpace(pod.NodeSelector["kubernetes.io/os"]))
	if osValue != "" && osValue != "linux" && osValue != "windows" {
		return fmt.Errorf("nodeSelector kubernetes.io/os 只支持 linux 或 windows")
	}
	windowsFieldUsed := false
	if pod.SecurityContext != nil && pod.SecurityContext.WindowsOptions != nil {
		windowsFieldUsed = true
	}
	for _, container := range pod.Containers {
		if container.SecurityContext != nil && container.SecurityContext.WindowsOptions != nil {
			windowsFieldUsed = true
		}
	}
	for _, container := range pod.InitContainers {
		if container.SecurityContext != nil && container.SecurityContext.WindowsOptions != nil {
			windowsFieldUsed = true
		}
	}
	if windowsFieldUsed && osValue != "windows" {
		return fmt.Errorf("Windows 专属字段要求 nodeSelector 设置 kubernetes.io/os=windows")
	}
	if osValue == "windows" && !windowsFieldUsed {
		return fmt.Errorf("Windows 工作负载需要配置 Windows 专属字段（如 windowsOptions）")
	}
	for _, toleration := range pod.Tolerations {
		if strings.TrimSpace(toleration.Key) == "" && toleration.Operator != corev1.TolerationOpExists {
			return fmt.Errorf("toleration 缺少 key 时必须使用 Exists 操作符")
		}
	}
	return nil
}

func applyWorkloadCommand(container *corev1.Container, raw any) error {
	if raw == nil {
		container.Command = nil
		return nil
	}
	if text, ok := raw.(string); ok {
		text = strings.TrimSpace(text)
		if text == "" {
			container.Command = nil
		} else {
			container.Command = []string{"sh", "-c", text}
		}
		return nil
	}
	command, err := decodeStringList(raw)
	if err != nil {
		return fmt.Errorf("command 必须是 shell 命令字符串或字符串数组: %w", err)
	}
	container.Command = command
	return nil
}

func decodeStringList(value any) ([]string, error) {
	switch typed := value.(type) {
	case []string:
		return append([]string(nil), typed...), nil
	case nil:
		return nil, nil
	default:
		return decodeWorkloadValue[[]string](value)
	}
}

func decodeWorkloadValue[T any](value any) (T, error) {
	var out T
	raw, err := json.Marshal(value)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	return out, nil
}

func applyWorkloadResourceFields(body map[string]any, container *corev1.Container) error {
	fields := []struct {
		key      string
		resource corev1.ResourceName
		limit    bool
	}{
		{"cpuRequest", corev1.ResourceCPU, false},
		{"cpuLimit", corev1.ResourceCPU, true},
		{"memoryRequest", corev1.ResourceMemory, false},
		{"memoryLimit", corev1.ResourceMemory, true},
	}
	changed := false
	for _, field := range fields {
		if _, exists := body[field.key]; exists {
			changed = true
			break
		}
	}
	if !changed {
		return nil
	}
	resources := container.Resources.DeepCopy()
	if resources.Requests == nil {
		resources.Requests = corev1.ResourceList{}
	}
	if resources.Limits == nil {
		resources.Limits = corev1.ResourceList{}
	}
	for _, field := range fields {
		raw, exists := body[field.key]
		if !exists {
			continue
		}
		text := ""
		if raw != nil {
			text = strings.TrimSpace(fmt.Sprint(raw))
		}
		target := resources.Requests
		if field.limit {
			target = resources.Limits
		}
		if text == "" {
			delete(target, field.resource)
			continue
		}
		quantity, err := resource.ParseQuantity(text)
		if err != nil || quantity.Sign() < 0 {
			return fmt.Errorf("%s 必须是合法的非负资源量: %s", field.key, text)
		}
		target[field.resource] = quantity
	}
	container.Resources = *resources
	return nil
}

func validateResourceRequirements(resources corev1.ResourceRequirements) error {
	for name, quantity := range resources.Requests {
		if quantity.Sign() < 0 {
			return fmt.Errorf("资源请求 %s 不能为负数", name)
		}
	}
	for name, quantity := range resources.Limits {
		if quantity.Sign() < 0 {
			return fmt.Errorf("资源限制 %s 不能为负数", name)
		}
	}
	for name, request := range resources.Requests {
		if limit, ok := resources.Limits[name]; ok && request.Cmp(limit) > 0 {
			return fmt.Errorf("资源请求 %s 不能大于资源限制", name)
		}
	}
	return nil
}

func workloadInteger(value any) (int64, error) {
	switch typed := value.(type) {
	case int:
		return int64(typed), nil
	case int32:
		return int64(typed), nil
	case int64:
		return typed, nil
	case float64:
		if typed != float64(int64(typed)) {
			return 0, fmt.Errorf("not an integer")
		}
		return int64(typed), nil
	case json.Number:
		return typed.Int64()
	case string:
		return strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
	default:
		return 0, fmt.Errorf("not an integer")
	}
}

func workloadText(value any) string {
	if value == nil {
		return ""
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "<nil>" {
		return ""
	}
	return text
}
