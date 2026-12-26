package main

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
)

func TestApplyDeploymentControllerSpec(t *testing.T) {
	spec := appsv1.DeploymentSpec{}
	body := map[string]any{
		"deploymentStrategy":      "RollingUpdate",
		"maxUnavailable":          "25%",
		"maxSurge":                "1",
		"minReadySeconds":         float64(5),
		"progressDeadlineSeconds": float64(600),
		"revisionHistoryLimit":    float64(5),
	}
	if err := applyDeploymentControllerSpec(body, &spec); err != nil {
		t.Fatalf("apply deployment spec: %v", err)
	}
	if spec.Strategy.Type != appsv1.RollingUpdateDeploymentStrategyType || spec.Strategy.RollingUpdate == nil {
		t.Fatalf("strategy = %#v", spec.Strategy)
	}
	if spec.Strategy.RollingUpdate.MaxUnavailable == nil || spec.Strategy.RollingUpdate.MaxUnavailable.String() != "25%" {
		t.Fatalf("maxUnavailable = %#v", spec.Strategy.RollingUpdate.MaxUnavailable)
	}
	if spec.Strategy.RollingUpdate.MaxSurge == nil || spec.Strategy.RollingUpdate.MaxSurge.IntValue() != 1 {
		t.Fatalf("maxSurge = %#v", spec.Strategy.RollingUpdate.MaxSurge)
	}
	if spec.MinReadySeconds != 5 || spec.ProgressDeadlineSeconds == nil || *spec.ProgressDeadlineSeconds != 600 || spec.RevisionHistoryLimit == nil || *spec.RevisionHistoryLimit != 5 {
		t.Fatalf("controller fields = min:%d progress:%v revision:%v", spec.MinReadySeconds, spec.ProgressDeadlineSeconds, spec.RevisionHistoryLimit)
	}
	if err := applyDeploymentControllerSpec(map[string]any{"deploymentStrategy": "Recreate"}, &spec); err != nil {
		t.Fatalf("switch strategy: %v", err)
	}
	if spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType || spec.Strategy.RollingUpdate != nil {
		t.Fatalf("Recreate strategy = %#v", spec.Strategy)
	}
	if spec.MinReadySeconds != 5 {
		t.Fatalf("unspecified minReadySeconds changed to %d", spec.MinReadySeconds)
	}
	if err := applyDeploymentControllerSpec(map[string]any{
		"minReadySeconds":         nil,
		"progressDeadlineSeconds": nil,
		"revisionHistoryLimit":    nil,
	}, &spec); err != nil {
		t.Fatalf("clear optional controller fields: %v", err)
	}
	if spec.MinReadySeconds != 0 || spec.ProgressDeadlineSeconds != nil || spec.RevisionHistoryLimit != nil {
		t.Fatalf("null fields were not cleared: min:%d progress:%v revision:%v", spec.MinReadySeconds, spec.ProgressDeadlineSeconds, spec.RevisionHistoryLimit)
	}
}

func TestApplyStatefulSetControllerSpecAndVolumeClaimTemplates(t *testing.T) {
	spec := appsv1.StatefulSetSpec{}
	body := map[string]any{
		"podManagementPolicy":  "Parallel",
		"updateStrategy":       "RollingUpdate",
		"updatePartition":      float64(1),
		"updateMaxUnavailable": "20%",
		"revisionHistoryLimit": float64(8),
		"volumeClaimTemplates": []any{
			map[string]any{
				"metadata": map[string]any{"name": "data"},
				"spec": map[string]any{
					"accessModes": []any{"ReadWriteOnce"},
					"resources":   map[string]any{"requests": map[string]any{"storage": "10Gi"}},
				},
			},
			map[string]any{
				"metadata": map[string]any{"name": "wal"},
				"spec": map[string]any{
					"accessModes": []any{"ReadWriteOnce"},
					"resources":   map[string]any{"requests": map[string]any{"storage": "2Gi"}},
				},
			},
		},
	}
	if err := applyStatefulSetControllerSpec(body, &spec); err != nil {
		t.Fatalf("apply statefulset spec: %v", err)
	}
	if spec.PodManagementPolicy != appsv1.ParallelPodManagement || spec.UpdateStrategy.Type != appsv1.RollingUpdateStatefulSetStrategyType {
		t.Fatalf("policy/strategy = %q/%#v", spec.PodManagementPolicy, spec.UpdateStrategy)
	}
	if spec.UpdateStrategy.RollingUpdate == nil || spec.UpdateStrategy.RollingUpdate.Partition == nil || *spec.UpdateStrategy.RollingUpdate.Partition != 1 {
		t.Fatalf("rolling update = %#v", spec.UpdateStrategy.RollingUpdate)
	}
	if spec.RevisionHistoryLimit == nil || *spec.RevisionHistoryLimit != 8 {
		t.Fatalf("revisionHistoryLimit = %v", spec.RevisionHistoryLimit)
	}
	if len(spec.VolumeClaimTemplates) != 2 || spec.VolumeClaimTemplates[0].Name != "data" || spec.VolumeClaimTemplates[1].Name != "wal" {
		t.Fatalf("volumeClaimTemplates = %#v", spec.VolumeClaimTemplates)
	}
}

func TestApplyDaemonSetControllerSpec(t *testing.T) {
	spec := appsv1.DaemonSetSpec{}
	body := map[string]any{
		"updateStrategy":       "RollingUpdate",
		"updateMaxUnavailable": "10%",
		"updateMaxSurge":       "1",
		"minReadySeconds":      float64(3),
		"revisionHistoryLimit": float64(4),
	}
	if err := applyDaemonSetControllerSpec(body, &spec); err != nil {
		t.Fatalf("apply daemonset spec: %v", err)
	}
	if spec.UpdateStrategy.Type != appsv1.RollingUpdateDaemonSetStrategyType || spec.UpdateStrategy.RollingUpdate == nil {
		t.Fatalf("updateStrategy = %#v", spec.UpdateStrategy)
	}
	if spec.UpdateStrategy.RollingUpdate.MaxUnavailable.String() != "10%" || spec.UpdateStrategy.RollingUpdate.MaxSurge.IntValue() != 1 {
		t.Fatalf("rolling update = %#v", spec.UpdateStrategy.RollingUpdate)
	}
	if spec.MinReadySeconds != 3 || spec.RevisionHistoryLimit == nil || *spec.RevisionHistoryLimit != 4 {
		t.Fatalf("controller fields = min:%d revision:%v", spec.MinReadySeconds, spec.RevisionHistoryLimit)
	}
}

func TestApplyJobControllerSpec(t *testing.T) {
	spec := batchv1.JobSpec{}
	body := map[string]any{
		"completions":             float64(3),
		"parallelism":             float64(2),
		"backoffLimit":            float64(4),
		"activeDeadlineSeconds":   float64(300),
		"ttlSecondsAfterFinished": float64(60),
	}
	if err := applyJobControllerSpec(body, &spec); err != nil {
		t.Fatalf("apply job spec: %v", err)
	}
	if spec.Completions == nil || *spec.Completions != 3 || spec.Parallelism == nil || *spec.Parallelism != 2 {
		t.Fatalf("completions/parallelism = %v/%v", spec.Completions, spec.Parallelism)
	}
	if spec.BackoffLimit == nil || *spec.BackoffLimit != 4 || spec.ActiveDeadlineSeconds == nil || *spec.ActiveDeadlineSeconds != 300 || spec.TTLSecondsAfterFinished == nil || *spec.TTLSecondsAfterFinished != 60 {
		t.Fatalf("job limits = %v/%v/%v", spec.BackoffLimit, spec.ActiveDeadlineSeconds, spec.TTLSecondsAfterFinished)
	}
}

func TestApplyCronJobControllerSpec(t *testing.T) {
	spec := batchv1.CronJobSpec{}
	body := map[string]any{
		"concurrencyPolicy":          "Forbid",
		"startingDeadlineSeconds":    float64(120),
		"successfulJobsHistoryLimit": float64(2),
		"failedJobsHistoryLimit":     float64(1),
		"timeZone":                   "Asia/Shanghai",
		"suspend":                    true,
	}
	if err := applyCronJobControllerSpec(body, &spec); err != nil {
		t.Fatalf("apply cronjob spec: %v", err)
	}
	if spec.ConcurrencyPolicy != batchv1.ForbidConcurrent || spec.StartingDeadlineSeconds == nil || *spec.StartingDeadlineSeconds != 120 {
		t.Fatalf("concurrency/deadline = %q/%v", spec.ConcurrencyPolicy, spec.StartingDeadlineSeconds)
	}
	if spec.SuccessfulJobsHistoryLimit == nil || *spec.SuccessfulJobsHistoryLimit != 2 || spec.FailedJobsHistoryLimit == nil || *spec.FailedJobsHistoryLimit != 1 {
		t.Fatalf("history limits = %v/%v", spec.SuccessfulJobsHistoryLimit, spec.FailedJobsHistoryLimit)
	}
	if spec.TimeZone == nil || *spec.TimeZone != "Asia/Shanghai" || spec.Suspend == nil || !*spec.Suspend {
		t.Fatalf("timeZone/suspend = %v/%v", spec.TimeZone, spec.Suspend)
	}
	if err := applyCronJobControllerSpec(map[string]any{"suspend": false}, &spec); err != nil {
		t.Fatalf("update suspend: %v", err)
	}
	if spec.Suspend == nil || *spec.Suspend {
		t.Fatalf("suspend was not cleared: %v", spec.Suspend)
	}
}
