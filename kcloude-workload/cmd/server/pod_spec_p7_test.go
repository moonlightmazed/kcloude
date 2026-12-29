package main

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestApplyWorkloadPodSpecSupportsSidecarContainers(t *testing.T) {
	pod := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx:1.25"}}}
	body := map[string]any{
		"image": "nginx:1.26",
		"containers": []any{
			map[string]any{"name": "app", "image": "nginx:1.25"},
			map[string]any{"name": "sidecar", "image": "busybox:1.36"},
		},
	}
	if err := applyWorkloadPodSpec(body, &pod, &pod.Containers[0], false); err != nil {
		t.Fatalf("applyWorkloadPodSpec: %v", err)
	}
	if len(pod.Containers) != 2 || pod.Containers[0].Name != "app" || pod.Containers[0].Image != "nginx:1.26" || pod.Containers[1].Name != "sidecar" {
		t.Fatalf("containers = %#v", pod.Containers)
	}
	dup := map[string]any{"containers": []any{
		map[string]any{"name": "sidecar", "image": "a"},
		map[string]any{"name": "sidecar", "image": "b"},
	}}
	if err := applyWorkloadPodSpec(dup, &pod, &pod.Containers[0], false); err == nil {
		t.Fatal("duplicate container names must be rejected")
	}
}

func TestApplyWorkloadPodSpecValidatesWindowsPlatform(t *testing.T) {
	pod := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "mcr.microsoft.com/windows/servercore:ltsc2022"}}}
	if err := applyWorkloadPodSpec(map[string]any{"nodeSelector": map[string]any{"kubernetes.io/os": "windows"}}, &pod, &pod.Containers[0], false); err == nil {
		t.Fatal("windows nodeSelector without windowsOptions must fail")
	}
	windowsPod := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "mcr.microsoft.com/windows/servercore:ltsc2022"}}}
	if err := applyWorkloadPodSpec(map[string]any{
		"nodeSelector":       map[string]any{"kubernetes.io/os": "windows"},
		"podSecurityContext": map[string]any{"windowsOptions": map[string]any{"runAsUserName": "ContainerAdministrator"}},
	}, &windowsPod, &windowsPod.Containers[0], false); err != nil {
		t.Fatalf("valid windows pod rejected: %v", err)
	}
	linuxPod := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx"}}}
	if err := applyWorkloadPodSpec(map[string]any{
		"podSecurityContext": map[string]any{"windowsOptions": map[string]any{"runAsUserName": "ContainerAdministrator"}},
	}, &linuxPod, &linuxPod.Containers[0], false); err == nil {
		t.Fatal("windowsOptions on linux pod must fail")
	}
}
