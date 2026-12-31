package main

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

func TestDrainOptionsFromBodyDefaultsAndValidates(t *testing.T) {
	opts, err := drainOptionsFromBody(map[string]any{})
	if err != nil {
		t.Fatalf("default options: %v", err)
	}
	if !opts.IgnoreDaemonSets || opts.DeleteEmptyDirData || opts.Force || opts.Timeout <= 0 {
		t.Fatalf("default drain options = %#v", opts)
	}
	opts, err = drainOptionsFromBody(map[string]any{
		"ignoreDaemonSets": false, "deleteEmptyDirData": true, "force": true,
		"timeoutSeconds": float64(30),
	})
	if err != nil {
		t.Fatalf("custom options: %v", err)
	}
	if opts.IgnoreDaemonSets || !opts.DeleteEmptyDirData || !opts.Force || opts.Timeout != 30*time.Second {
		t.Fatalf("custom drain options = %#v", opts)
	}
	for _, body := range []map[string]any{
		{"timeoutSeconds": float64(0)},
		{"timeoutSeconds": float64(3601)},
		{"timeoutSeconds": "abc"},
	} {
		if _, err := drainOptionsFromBody(body); err == nil {
			t.Errorf("body %#v should be rejected", body)
		}
	}
}

func TestApplyNodeMetadataUpdatesLabelsAnnotationsAndTaints(t *testing.T) {
	node := &corev1.Node{}
	node.Labels = map[string]string{"keep": "yes", "remove": "old"}
	node.Annotations = map[string]string{"old-annotation": "value"}
	err := applyNodeMetadata(node, map[string]any{
		"labels":      map[string]any{"remove": nil, "team": "platform"},
		"annotations": map[string]any{"owner": "alice", "old-annotation": nil},
		"taints": []any{
			map[string]any{"key": "dedicated", "value": "gpu", "effect": "NoSchedule"},
		},
	})
	if err != nil {
		t.Fatalf("applyNodeMetadata: %v", err)
	}
	if node.Labels["keep"] != "yes" || node.Labels["team"] != "platform" {
		t.Fatalf("labels = %v", node.Labels)
	}
	if _, exists := node.Labels["remove"]; exists {
		t.Fatalf("removed label still present: %v", node.Labels)
	}
	if node.Annotations["owner"] != "alice" {
		t.Fatalf("annotations = %v", node.Annotations)
	}
	if _, exists := node.Annotations["old-annotation"]; exists {
		t.Fatalf("removed annotation still present: %v", node.Annotations)
	}
	if len(node.Spec.Taints) != 1 || node.Spec.Taints[0].Key != "dedicated" || node.Spec.Taints[0].Value != "gpu" || node.Spec.Taints[0].Effect != corev1.TaintEffectNoSchedule {
		t.Fatalf("taints = %#v", node.Spec.Taints)
	}
	if err := applyNodeMetadata(node, map[string]any{
		"taints": []any{map[string]any{"key": "bad", "effect": "Invalid"}},
	}); err == nil {
		t.Fatal("invalid taint effect must be rejected")
	}
}
