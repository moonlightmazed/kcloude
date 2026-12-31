package main

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestBuildVolumeSnapshotObjectIncludesClass(t *testing.T) {
	object := buildVolumeSnapshotObject("snap-a", "team-a", "pvc-a", "csi-hostpath-snapclass")
	className, found, err := unstructured.NestedString(object.Object, "spec", "volumeSnapshotClassName")
	if err != nil || !found || className != "csi-hostpath-snapclass" {
		t.Fatalf("volumeSnapshotClassName = %q found=%v err=%v", className, found, err)
	}
	pvc, found, err := unstructured.NestedString(object.Object, "spec", "source", "persistentVolumeClaimName")
	if err != nil || !found || pvc != "pvc-a" {
		t.Fatalf("source PVC = %q found=%v err=%v", pvc, found, err)
	}
}

func TestChooseSnapshotClassName(t *testing.T) {
	defaultClass := unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name": "default-class",
			"annotations": map[string]any{
				"snapshot.storage.kubernetes.io/is-default-class": "true",
			},
		},
	}}
	otherClass := unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "other-class"},
	}}
	if got, err := chooseSnapshotClassName(map[string]any{"snapshotClass": "explicit-class"}, nil); err != nil || got != "explicit-class" {
		t.Fatalf("explicit class = %q, %v", got, err)
	}
	if got, err := chooseSnapshotClassName(map[string]any{}, []unstructured.Unstructured{otherClass, defaultClass}); err != nil || got != "default-class" {
		t.Fatalf("default class = %q, %v", got, err)
	}
	if got, err := chooseSnapshotClassName(map[string]any{}, []unstructured.Unstructured{otherClass}); err != nil || got != "other-class" {
		t.Fatalf("single class = %q, %v", got, err)
	}
	if _, err := chooseSnapshotClassName(map[string]any{}, []unstructured.Unstructured{otherClass, {Object: map[string]any{"metadata": map[string]any{"name": "third-class"}}}}); err == nil {
		t.Fatal("multiple non-default classes without explicit selection must fail")
	}
}
