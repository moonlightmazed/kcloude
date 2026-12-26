package main

import (
	"fmt"
	"math"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func applyDeploymentControllerSpec(body map[string]any, spec *appsv1.DeploymentSpec) error {
	if raw, exists := body["deploymentStrategy"]; exists {
		switch strings.ToLower(workloadText(raw)) {
		case "rollingupdate":
			spec.Strategy.Type = appsv1.RollingUpdateDeploymentStrategyType
			if spec.Strategy.RollingUpdate == nil {
				spec.Strategy.RollingUpdate = &appsv1.RollingUpdateDeployment{}
			}
		case "recreate":
			spec.Strategy.Type = appsv1.RecreateDeploymentStrategyType
			spec.Strategy.RollingUpdate = nil
		case "":
			// 留空保持当前策略。
		default:
			return fmt.Errorf("deploymentStrategy 仅支持 RollingUpdate 或 Recreate")
		}
	}
	for _, key := range []string{"maxUnavailable", "maxSurge"} {
		if _, exists := body[key]; exists && spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
			if spec.Strategy.Type == "" {
				spec.Strategy.Type = appsv1.RollingUpdateDeploymentStrategyType
			}
			if spec.Strategy.RollingUpdate == nil {
				spec.Strategy.RollingUpdate = &appsv1.RollingUpdateDeployment{}
			}
		}
	}
	if spec.Strategy.RollingUpdate != nil {
		if raw, exists := body["maxUnavailable"]; exists {
			value, err := controllerIntOrString(raw)
			if err != nil {
				return fmt.Errorf("maxUnavailable 格式无效: %w", err)
			}
			spec.Strategy.RollingUpdate.MaxUnavailable = value
		}
		if raw, exists := body["maxSurge"]; exists {
			value, err := controllerIntOrString(raw)
			if err != nil {
				return fmt.Errorf("maxSurge 格式无效: %w", err)
			}
			spec.Strategy.RollingUpdate.MaxSurge = value
		}
	}
	if raw, exists := body["minReadySeconds"]; exists {
		value, _, err := controllerNonNegativeInt32(raw, "minReadySeconds")
		if err != nil {
			return err
		}
		if value != nil {
			spec.MinReadySeconds = *value
		} else {
			spec.MinReadySeconds = 0
		}
	}
	if raw, exists := body["progressDeadlineSeconds"]; exists {
		value, err := controllerPositiveInt32(raw, "progressDeadlineSeconds")
		if err != nil {
			return err
		}
		spec.ProgressDeadlineSeconds = value
	}
	if raw, exists := body["revisionHistoryLimit"]; exists {
		value, _, err := controllerNonNegativeInt32(raw, "revisionHistoryLimit")
		if err != nil {
			return err
		}
		spec.RevisionHistoryLimit = value
	}
	return nil
}

func applyStatefulSetControllerSpec(body map[string]any, spec *appsv1.StatefulSetSpec) error {
	if raw, exists := body["podManagementPolicy"]; exists {
		switch strings.ToLower(workloadText(raw)) {
		case "orderedready":
			spec.PodManagementPolicy = appsv1.OrderedReadyPodManagement
		case "parallel":
			spec.PodManagementPolicy = appsv1.ParallelPodManagement
		case "":
		default:
			return fmt.Errorf("podManagementPolicy 仅支持 OrderedReady 或 Parallel")
		}
	}
	if raw, exists := body["updateStrategy"]; exists {
		switch strings.ToLower(workloadText(raw)) {
		case "rollingupdate":
			spec.UpdateStrategy.Type = appsv1.RollingUpdateStatefulSetStrategyType
			if spec.UpdateStrategy.RollingUpdate == nil {
				spec.UpdateStrategy.RollingUpdate = &appsv1.RollingUpdateStatefulSetStrategy{}
			}
		case "ondelete":
			spec.UpdateStrategy.Type = appsv1.OnDeleteStatefulSetStrategyType
			spec.UpdateStrategy.RollingUpdate = nil
		case "":
		default:
			return fmt.Errorf("updateStrategy 仅支持 RollingUpdate 或 OnDelete")
		}
	}
	if hasAnyKey(body, "updatePartition", "updateMaxUnavailable") && spec.UpdateStrategy.Type != appsv1.OnDeleteStatefulSetStrategyType {
		if spec.UpdateStrategy.Type == "" {
			spec.UpdateStrategy.Type = appsv1.RollingUpdateStatefulSetStrategyType
		}
		if spec.UpdateStrategy.RollingUpdate == nil {
			spec.UpdateStrategy.RollingUpdate = &appsv1.RollingUpdateStatefulSetStrategy{}
		}
		if raw, exists := body["updatePartition"]; exists {
			value, _, err := controllerNonNegativeInt32(raw, "updatePartition")
			if err != nil {
				return err
			}
			spec.UpdateStrategy.RollingUpdate.Partition = value
		}
		if raw, exists := body["updateMaxUnavailable"]; exists {
			value, err := controllerIntOrString(raw)
			if err != nil {
				return fmt.Errorf("updateMaxUnavailable 格式无效: %w", err)
			}
			spec.UpdateStrategy.RollingUpdate.MaxUnavailable = value
		}
	}
	if raw, exists := body["revisionHistoryLimit"]; exists {
		value, _, err := controllerNonNegativeInt32(raw, "revisionHistoryLimit")
		if err != nil {
			return err
		}
		spec.RevisionHistoryLimit = value
	}
	if raw, exists := body["volumeClaimTemplates"]; exists {
		if raw == nil {
			spec.VolumeClaimTemplates = nil
		} else {
			templates, err := decodeWorkloadValue[[]corev1.PersistentVolumeClaim](raw)
			if err != nil {
				return fmt.Errorf("volumeClaimTemplates 格式无效: %w", err)
			}
			for index := range templates {
				if strings.TrimSpace(templates[index].Name) == "" {
					return fmt.Errorf("volumeClaimTemplates[%d] 缺少 metadata.name", index)
				}
			}
			spec.VolumeClaimTemplates = templates
		}
	}
	return nil
}

func applyDaemonSetControllerSpec(body map[string]any, spec *appsv1.DaemonSetSpec) error {
	if raw, exists := body["updateStrategy"]; exists {
		switch strings.ToLower(workloadText(raw)) {
		case "rollingupdate":
			spec.UpdateStrategy.Type = appsv1.RollingUpdateDaemonSetStrategyType
			if spec.UpdateStrategy.RollingUpdate == nil {
				spec.UpdateStrategy.RollingUpdate = &appsv1.RollingUpdateDaemonSet{}
			}
		case "ondelete":
			spec.UpdateStrategy.Type = appsv1.OnDeleteDaemonSetStrategyType
			spec.UpdateStrategy.RollingUpdate = nil
		case "":
		default:
			return fmt.Errorf("updateStrategy 仅支持 RollingUpdate 或 OnDelete")
		}
	}
	if hasAnyKey(body, "updateMaxUnavailable", "updateMaxSurge") && spec.UpdateStrategy.Type != appsv1.OnDeleteDaemonSetStrategyType {
		if spec.UpdateStrategy.Type == "" {
			spec.UpdateStrategy.Type = appsv1.RollingUpdateDaemonSetStrategyType
		}
		if spec.UpdateStrategy.RollingUpdate == nil {
			spec.UpdateStrategy.RollingUpdate = &appsv1.RollingUpdateDaemonSet{}
		}
		if raw, exists := body["updateMaxUnavailable"]; exists {
			value, err := controllerIntOrString(raw)
			if err != nil {
				return fmt.Errorf("updateMaxUnavailable 格式无效: %w", err)
			}
			spec.UpdateStrategy.RollingUpdate.MaxUnavailable = value
		}
		if raw, exists := body["updateMaxSurge"]; exists {
			value, err := controllerIntOrString(raw)
			if err != nil {
				return fmt.Errorf("updateMaxSurge 格式无效: %w", err)
			}
			spec.UpdateStrategy.RollingUpdate.MaxSurge = value
		}
	}
	if raw, exists := body["minReadySeconds"]; exists {
		value, _, err := controllerNonNegativeInt32(raw, "minReadySeconds")
		if err != nil {
			return err
		}
		if value != nil {
			spec.MinReadySeconds = *value
		} else {
			spec.MinReadySeconds = 0
		}
	}
	if raw, exists := body["revisionHistoryLimit"]; exists {
		value, _, err := controllerNonNegativeInt32(raw, "revisionHistoryLimit")
		if err != nil {
			return err
		}
		spec.RevisionHistoryLimit = value
	}
	return nil
}

func applyJobControllerSpec(body map[string]any, spec *batchv1.JobSpec) error {
	for _, field := range []struct {
		key    string
		target **int32
	}{
		{"completions", &spec.Completions},
		{"parallelism", &spec.Parallelism},
		{"backoffLimit", &spec.BackoffLimit},
	} {
		if raw, exists := body[field.key]; exists {
			value, _, err := controllerNonNegativeInt32(raw, field.key)
			if err != nil {
				return err
			}
			*field.target = value
		}
	}
	if raw, exists := body["activeDeadlineSeconds"]; exists {
		value, err := controllerPositiveInt64(raw, "activeDeadlineSeconds")
		if err != nil {
			return err
		}
		spec.ActiveDeadlineSeconds = value
	}
	if raw, exists := body["ttlSecondsAfterFinished"]; exists {
		value, _, err := controllerNonNegativeInt32(raw, "ttlSecondsAfterFinished")
		if err != nil {
			return err
		}
		spec.TTLSecondsAfterFinished = value
	}
	return nil
}

func applyCronJobControllerSpec(body map[string]any, spec *batchv1.CronJobSpec) error {
	if raw, exists := body["concurrencyPolicy"]; exists {
		switch strings.ToLower(workloadText(raw)) {
		case "allow":
			spec.ConcurrencyPolicy = batchv1.AllowConcurrent
		case "forbid":
			spec.ConcurrencyPolicy = batchv1.ForbidConcurrent
		case "replace":
			spec.ConcurrencyPolicy = batchv1.ReplaceConcurrent
		case "":
		default:
			return fmt.Errorf("concurrencyPolicy 仅支持 Allow、Forbid 或 Replace")
		}
	}
	if raw, exists := body["startingDeadlineSeconds"]; exists {
		value, err := controllerNonNegativeInt64(raw, "startingDeadlineSeconds")
		if err != nil {
			return err
		}
		spec.StartingDeadlineSeconds = value
	}
	if raw, exists := body["successfulJobsHistoryLimit"]; exists {
		value, _, err := controllerNonNegativeInt32(raw, "successfulJobsHistoryLimit")
		if err != nil {
			return err
		}
		spec.SuccessfulJobsHistoryLimit = value
	}
	if raw, exists := body["failedJobsHistoryLimit"]; exists {
		value, _, err := controllerNonNegativeInt32(raw, "failedJobsHistoryLimit")
		if err != nil {
			return err
		}
		spec.FailedJobsHistoryLimit = value
	}
	if raw, exists := body["timeZone"]; exists {
		text := workloadText(raw)
		if text == "" {
			spec.TimeZone = nil
		} else {
			spec.TimeZone = &text
		}
	}
	if raw, exists := body["suspend"]; exists {
		value, err := controllerBool(raw)
		if err != nil {
			return fmt.Errorf("suspend 必须是布尔值")
		}
		spec.Suspend = &value
	}
	return nil
}

func controllerNonNegativeInt32(raw any, field string) (*int32, bool, error) {
	value, exists, err := controllerInt64(raw, field, false)
	if err != nil || !exists {
		return nil, exists, err
	}
	if value == nil {
		return nil, true, nil
	}
	if *value > math.MaxInt32 {
		return nil, true, fmt.Errorf("%s 超出 int32 范围", field)
	}
	converted := int32(*value)
	return &converted, true, nil
}

func controllerPositiveInt32(raw any, field string) (*int32, error) {
	value, exists, err := controllerInt64(raw, field, true)
	if err != nil || !exists {
		return nil, err
	}
	if value == nil {
		return nil, nil
	}
	if *value > math.MaxInt32 {
		return nil, fmt.Errorf("%s 超出 int32 范围", field)
	}
	converted := int32(*value)
	return &converted, nil
}

func controllerNonNegativeInt64(raw any, field string) (*int64, error) {
	value, exists, err := controllerInt64(raw, field, false)
	if err != nil || !exists {
		return nil, err
	}
	if value == nil {
		return nil, nil
	}
	return value, nil
}

func controllerPositiveInt64(raw any, field string) (*int64, error) {
	value, exists, err := controllerInt64(raw, field, true)
	if err != nil || !exists {
		return nil, err
	}
	if value == nil {
		return nil, nil
	}
	return value, nil
}

func controllerInt64(raw any, field string, positive bool) (*int64, bool, error) {
	if raw == nil {
		return nil, true, nil
	}
	value, err := workloadInteger(raw)
	if err != nil {
		return nil, true, fmt.Errorf("%s 必须是整数", field)
	}
	if positive && value <= 0 {
		return nil, true, fmt.Errorf("%s 必须大于 0", field)
	}
	if !positive && value < 0 {
		return nil, true, fmt.Errorf("%s 不能为负数", field)
	}
	return &value, true, nil
}

func controllerIntOrString(raw any) (*intstr.IntOrString, error) {
	if raw == nil {
		return nil, nil
	}
	text := workloadText(raw)
	if text == "" {
		return nil, nil
	}
	if integer, err := workloadInteger(text); err == nil {
		if integer > math.MaxInt32 || integer < math.MinInt32 {
			return nil, fmt.Errorf("整数超出范围")
		}
		value := intstr.FromInt32(int32(integer))
		return &value, nil
	}
	value := intstr.FromString(text)
	return &value, nil
}

func controllerBool(raw any) (bool, error) {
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
	return false, fmt.Errorf("not a boolean")
}

func hasAnyKey(body map[string]any, keys ...string) bool {
	for _, key := range keys {
		if _, exists := body[key]; exists {
			return true
		}
	}
	return false
}
