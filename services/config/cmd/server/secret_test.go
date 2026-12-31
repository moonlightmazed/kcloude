package main

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestSecretImmutableGuard(t *testing.T) {
	if err := secretImmutableGuard(true, map[string]any{"data": map[string]any{"k": "v"}}); err == nil {
		t.Fatal("immutable Secret data update must be rejected")
	}
	if err := secretImmutableGuard(true, map[string]any{"stringData": map[string]any{"k": "v"}}); err == nil {
		t.Fatal("immutable Secret stringData update must be rejected")
	}
	if err := secretImmutableGuard(true, map[string]any{"immutable": false}); err == nil {
		t.Fatal("immutable Secret cannot be changed back to mutable")
	}
	if err := secretImmutableGuard(true, map[string]any{"immutable": true}); err != nil {
		t.Fatalf("keeping immutable=true should be allowed: %v", err)
	}
	if err := secretImmutableGuard(false, map[string]any{"data": map[string]any{"k": "v"}}); err != nil {
		t.Fatalf("mutable Secret update should be allowed: %v", err)
	}
}

func TestSecretPodSpecUsage(t *testing.T) {
	spec := corev1.PodSpec{
		ImagePullSecrets: []corev1.LocalObjectReference{{Name: "demo"}},
		Volumes: []corev1.Volume{{
			Name: "credentials",
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{SecretName: "demo"},
			},
		}},
		Containers: []corev1.Container{{
			Name: "app",
			EnvFrom: []corev1.EnvFromSource{{
				SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "demo"}},
			}},
			Env: []corev1.EnvVar{{
				Name: "PASSWORD",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "demo"}, Key: "password"},
				},
			}},
		}},
	}
	usages := secretPodSpecUsage(spec, "demo")
	want := map[string]bool{"imagePullSecrets": true, "volume": true, "container envFrom": true, "container env": true}
	if len(usages) != len(want) {
		t.Fatalf("usages = %v, want %v", usages, want)
	}
	for _, usage := range usages {
		if !want[usage] {
			t.Fatalf("unexpected usage %q in %v", usage, usages)
		}
	}
	if got := secretPodSpecUsage(spec, "other"); len(got) != 0 {
		t.Fatalf("unrelated secret usages = %v", got)
	}
}
