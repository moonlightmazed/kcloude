package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
)

type nodeDrainOptions struct {
	IgnoreDaemonSets   bool
	DeleteEmptyDirData bool
	Force              bool
	Timeout            time.Duration
}

func optionalBool(body map[string]any, key string, fallback bool) (bool, error) {
	if _, exists := body[key]; !exists {
		return fallback, nil
	}
	value, ok := crud.Bool(body, key)
	if !ok {
		return false, fmt.Errorf("%s 必须是布尔值", key)
	}
	return value, nil
}

func drainOptionsFromBody(body map[string]any) (nodeDrainOptions, error) {
	ignoreDS, err := optionalBool(body, "ignoreDaemonSets", true)
	if err != nil {
		return nodeDrainOptions{}, err
	}
	deleteEmptyDir, err := optionalBool(body, "deleteEmptyDirData", false)
	if err != nil {
		return nodeDrainOptions{}, err
	}
	force, err := optionalBool(body, "force", false)
	if err != nil {
		return nodeDrainOptions{}, err
	}
	timeoutSeconds := 45
	if _, exists := body["timeoutSeconds"]; exists {
		value, ok := crud.Int(body, "timeoutSeconds")
		if !ok {
			return nodeDrainOptions{}, fmt.Errorf("timeoutSeconds 必须是整数")
		}
		if value < 1 || value > 3600 {
			return nodeDrainOptions{}, fmt.Errorf("timeoutSeconds 必须在 1 到 3600 之间")
		}
		timeoutSeconds = value
	}
	return nodeDrainOptions{
		IgnoreDaemonSets: ignoreDS, DeleteEmptyDirData: deleteEmptyDir, Force: force,
		Timeout: time.Duration(timeoutSeconds) * time.Second,
	}, nil
}

func stringMapPatch(raw any) (map[string]*string, error) {
	values, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("字段必须是键值对象")
	}
	out := make(map[string]*string, len(values))
	for key, value := range values {
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, fmt.Errorf("键不能为空")
		}
		if value == nil {
			out[key] = nil
			continue
		}
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("字段 %s 的值必须是字符串", key)
		}
		copyValue := text
		out[key] = &copyValue
	}
	return out, nil
}

func applyStringMapPatch(target *map[string]string, patch map[string]*string) {
	if *target == nil {
		*target = map[string]string{}
	}
	for key, value := range patch {
		if value == nil {
			delete(*target, key)
		} else {
			(*target)[key] = *value
		}
	}
}

func parseTaintPatches(raw any) ([]corev1.Taint, error) {
	items, ok := raw.([]any)
	if !ok {
		if typed, ok := raw.([]map[string]any); ok {
			items = make([]any, len(typed))
			for i := range typed {
				items[i] = typed[i]
			}
		} else {
			return nil, fmt.Errorf("taints 必须是数组")
		}
	}
	taints := make([]corev1.Taint, 0, len(items))
	for _, rawItem := range items {
		item, ok := rawItem.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("taint 必须是对象")
		}
		key := strings.TrimSpace(targetName(item["key"]))
		if key == "" {
			return nil, fmt.Errorf("taint key 不能为空")
		}
		effect := corev1.TaintEffect(strings.TrimSpace(targetName(item["effect"])))
		switch effect {
		case corev1.TaintEffectNoSchedule, corev1.TaintEffectPreferNoSchedule, corev1.TaintEffectNoExecute:
		default:
			return nil, fmt.Errorf("taint effect 必须是 NoSchedule、PreferNoSchedule 或 NoExecute")
		}
		taints = append(taints, corev1.Taint{
			Key: key, Value: targetName(item["value"]), Effect: effect,
		})
	}
	return taints, nil
}

func applyNodeMetadata(node *corev1.Node, body map[string]any) error {
	updated := false
	if raw, exists := body["labels"]; exists {
		patch, err := stringMapPatch(raw)
		if err != nil {
			return fmt.Errorf("labels: %w", err)
		}
		applyStringMapPatch(&node.Labels, patch)
		updated = true
	}
	if raw, exists := body["annotations"]; exists {
		patch, err := stringMapPatch(raw)
		if err != nil {
			return fmt.Errorf("annotations: %w", err)
		}
		applyStringMapPatch(&node.Annotations, patch)
		updated = true
	}
	if raw, exists := body["taints"]; exists {
		taints, err := parseTaintPatches(raw)
		if err != nil {
			return err
		}
		node.Spec.Taints = taints
		updated = true
	}
	if !updated {
		return fmt.Errorf("请提供 labels、annotations 或 taints")
	}
	return nil
}

func nodeMetadataAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, _, clients, err := nodeActionClients(ctx, a)
	if err != nil {
		return nil, err
	}
	var updated *corev1.Node
	for attempt := 0; attempt < 3; attempt++ {
		node, err := clients.Kube.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取节点失败: %v", err)
		}
		if err := applyNodeMetadata(node, a.Body); err != nil {
			return nil, err
		}
		updated, err = clients.Kube.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
		if err == nil {
			break
		}
		if !apierrors.IsConflict(err) || attempt == 2 {
			return nil, fmt.Errorf("更新节点元数据失败: %v", err)
		}
		time.Sleep(time.Duration(attempt+1) * 100 * time.Millisecond)
	}
	a.Current["labels"] = updated.Labels
	a.Current["annotations"] = updated.Annotations
	a.Current["taints"] = nodeTaintsText(updated)
	a.Current["schedulable"] = !updated.Spec.Unschedulable
	return a.Save(ctx)
}

func drainPodBlockReason(pod corev1.Pod, opts nodeDrainOptions) (skip bool, reason string) {
	if _, mirror := pod.Annotations["kubernetes.io/config.mirror"]; mirror {
		return true, "mirror pod"
	}
	for _, ref := range pod.OwnerReferences {
		if ref.Kind == "DaemonSet" {
			if opts.IgnoreDaemonSets {
				return true, "DaemonSet pod"
			}
			return false, "DaemonSet pod requires ignoreDaemonSets"
		}
	}
	if !opts.DeleteEmptyDirData && !opts.Force {
		for _, volume := range pod.Spec.Volumes {
			if volume.EmptyDir != nil {
				return false, "pod uses emptyDir; enable deleteEmptyDirData or force"
			}
		}
	}
	managed := false
	for _, ref := range pod.OwnerReferences {
		switch ref.Kind {
		case "ReplicaSet", "StatefulSet", "Job", "ReplicationController":
			managed = true
		}
	}
	if !managed && !opts.Force {
		return false, "unmanaged pod requires force"
	}
	return false, ""
}
