package main

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestApplyWorkloadPodSpecBuildsStructuredContainer(t *testing.T) {
	container := corev1.Container{Name: "app", Image: "nginx:1.25"}
	pod := corev1.PodSpec{Containers: []corev1.Container{container}}
	body := map[string]any{
		"containerName":      "web",
		"imagePullPolicy":    "IfNotPresent",
		"command":            "echo ready && sleep 3600",
		"args":               []any{"--mode", "prod"},
		"cpuRequest":         "100m",
		"cpuLimit":           "500m",
		"memoryRequest":      "128Mi",
		"memoryLimit":        "512Mi",
		"serviceAccountName": "web-sa",
		"nodeSelector":       map[string]any{"kubernetes.io/os": "linux"},
		"env": []any{
			map[string]any{"name": "APP_ENV", "value": "prod"},
		},
		"ports": []any{
			map[string]any{"name": "http", "containerPort": float64(8080), "protocol": "TCP"},
		},
		"livenessProbe": map[string]any{
			"httpGet":             map[string]any{"path": "/healthz", "port": float64(8080)},
			"initialDelaySeconds": float64(5),
			"periodSeconds":       float64(10),
		},
		"tolerations": []any{
			map[string]any{"key": "dedicated", "operator": "Equal", "value": "web", "effect": "NoSchedule"},
		},
		"podSecurityContext":  map[string]any{"runAsNonRoot": true},
		"securityContext":     map[string]any{"readOnlyRootFilesystem": true},
		"volumes":             []any{map[string]any{"name": "tmp", "emptyDir": map[string]any{}}},
		"volumeMounts":        []any{map[string]any{"name": "tmp", "mountPath": "/tmp"}},
		"imagePullSecrets":    []any{map[string]any{"name": "registry-auth"}},
		"terminationGraceSec": float64(15),
	}
	if err := applyWorkloadPodSpec(body, &pod, &container, false); err != nil {
		t.Fatalf("applyWorkloadPodSpec: %v", err)
	}
	if container.Name != "web" || container.ImagePullPolicy != corev1.PullIfNotPresent {
		t.Fatalf("container identity/pull policy = %q/%q", container.Name, container.ImagePullPolicy)
	}
	if len(container.Command) != 3 || container.Command[0] != "sh" || container.Command[2] != "echo ready && sleep 3600" {
		t.Fatalf("command = %#v", container.Command)
	}
	if len(container.Args) != 2 || container.Args[0] != "--mode" {
		t.Fatalf("args = %#v", container.Args)
	}
	if got := container.Resources.Requests.Cpu().String(); got != "100m" {
		t.Fatalf("cpu request = %s", got)
	}
	if got := container.Resources.Limits.Memory().String(); got != "512Mi" {
		t.Fatalf("memory limit = %s", got)
	}
	if len(container.Env) != 1 || container.Env[0].Name != "APP_ENV" || container.Env[0].Value != "prod" {
		t.Fatalf("env = %#v", container.Env)
	}
	if len(container.Ports) != 1 || container.Ports[0].ContainerPort != 8080 {
		t.Fatalf("ports = %#v", container.Ports)
	}
	if container.LivenessProbe == nil || container.LivenessProbe.HTTPGet == nil || container.LivenessProbe.HTTPGet.Path != "/healthz" {
		t.Fatalf("liveness probe = %#v", container.LivenessProbe)
	}
	if pod.ServiceAccountName != "web-sa" || pod.NodeSelector["kubernetes.io/os"] != "linux" {
		t.Fatalf("pod scheduling fields = sa:%q selector:%v", pod.ServiceAccountName, pod.NodeSelector)
	}
	if len(pod.Tolerations) != 1 || pod.Tolerations[0].Key != "dedicated" {
		t.Fatalf("tolerations = %#v", pod.Tolerations)
	}
	if pod.SecurityContext == nil || pod.SecurityContext.RunAsNonRoot == nil || !*pod.SecurityContext.RunAsNonRoot {
		t.Fatalf("pod security context = %#v", pod.SecurityContext)
	}
	if container.SecurityContext == nil || container.SecurityContext.ReadOnlyRootFilesystem == nil || !*container.SecurityContext.ReadOnlyRootFilesystem {
		t.Fatalf("container security context = %#v", container.SecurityContext)
	}
	if len(pod.Volumes) != 1 || len(container.VolumeMounts) != 1 || len(pod.ImagePullSecrets) != 1 {
		t.Fatalf("volumes/mounts/pull secrets = %#v %#v %#v", pod.Volumes, container.VolumeMounts, pod.ImagePullSecrets)
	}
}

func TestApplyWorkloadPodSpecUpdateOnlyTouchesExplicitFields(t *testing.T) {
	container := corev1.Container{
		Name: "app", Image: "nginx:1.25",
		Env:           []corev1.EnvVar{{Name: "KEEP", Value: "yes"}},
		LivenessProbe: &corev1.Probe{InitialDelaySeconds: 5},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
		},
	}
	pod := corev1.PodSpec{Containers: []corev1.Container{container}, ServiceAccountName: "existing-sa"}
	if err := applyWorkloadPodSpec(map[string]any{"image": "nginx:1.26"}, &pod, &container, true); err != nil {
		t.Fatalf("update: %v", err)
	}
	if container.Env[0].Name != "KEEP" || container.LivenessProbe == nil {
		t.Fatalf("unspecified env/probe were cleared: %#v %#v", container.Env, container.LivenessProbe)
	}
	if pod.ServiceAccountName != "existing-sa" {
		t.Fatalf("unspecified serviceAccountName = %q", pod.ServiceAccountName)
	}
	if got := container.Resources.Requests.Cpu().String(); got != "100m" {
		t.Fatalf("unspecified resources changed: %s", got)
	}
	if err := applyWorkloadPodSpec(map[string]any{
		"resources":     map[string]any{},
		"env":           []any{},
		"livenessProbe": nil,
	}, &pod, &container, true); err != nil {
		t.Fatalf("explicit clear: %v", err)
	}
	if len(container.Env) != 0 || container.LivenessProbe != nil || len(container.Resources.Requests) != 0 || len(container.Resources.Limits) != 0 {
		t.Fatalf("explicit clear failed: env=%#v probe=%#v resources=%#v", container.Env, container.LivenessProbe, container.Resources)
	}
}

func TestApplyWorkloadPodSpecRejectsInvalidQuantities(t *testing.T) {
	container := corev1.Container{Name: "app", Image: "nginx:1.25"}
	pod := corev1.PodSpec{Containers: []corev1.Container{container}}
	for _, body := range []map[string]any{
		{"cpuRequest": "not-a-quantity"},
		{"memoryLimit": "-1Gi"},
	} {
		if err := applyWorkloadPodSpec(body, &pod, &container, false); err == nil {
			t.Fatalf("invalid quantity %v should be rejected", body)
		}
	}
}

func TestApplyWorkloadPodSpecInitContainers(t *testing.T) {
	container := corev1.Container{Name: "app", Image: "nginx:1.25"}
	pod := corev1.PodSpec{Containers: []corev1.Container{container}}
	body := map[string]any{
		"initContainers": []any{map[string]any{
			"name": "init-data", "image": "busybox:1.36",
			"command": []any{"sh", "-c", "echo init"},
		}},
	}
	if err := applyWorkloadPodSpec(body, &pod, &container, false); err != nil {
		t.Fatalf("apply initContainers: %v", err)
	}
	if len(pod.InitContainers) != 1 || pod.InitContainers[0].Name != "init-data" || len(pod.InitContainers[0].Command) != 3 {
		t.Fatalf("initContainers = %#v", pod.InitContainers)
	}
}
