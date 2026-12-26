package main

import (
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app/server"
	"k8s.io/apimachinery/pkg/runtime/schema"

	kubeclient "kcloude/kcloude-common/k8s"
)

func registerLiveResources(h *server.Hertz) {
	kubeclient.RegisterLiveResource(h, kubeclient.LiveResourceConfig{
		Module: "workload", Resource: "replicasets",
		GVR:  schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"},
		Kind: "ReplicaSet", Namespaced: true, Summary: replicaSetSummary,
	})
}

func replicaSetSummary(object map[string]any, _ string) map[string]any {
	spec, _ := object["spec"].(map[string]any)
	status, _ := object["status"].(map[string]any)
	metadata, _ := object["metadata"].(map[string]any)
	desired := intOfValue(spec["replicas"])
	ready := intOfValue(status["readyReplicas"])
	state := "Running"
	if desired == 0 {
		state = "ScaledToZero"
	} else if ready < desired {
		state = "Progressing"
	}
	owner := ""
	if owners, ok := metadata["ownerReferences"].([]any); ok {
		for _, raw := range owners {
			ownerRef, _ := raw.(map[string]any)
			if strings.EqualFold(mapString(ownerRef, "kind", ""), "Deployment") {
				owner = mapString(ownerRef, "name", "")
				break
			}
		}
	}
	revision := ""
	if annotations, ok := metadata["annotations"].(map[string]any); ok {
		revision = mapString(annotations, "deployment.kubernetes.io/revision", "")
	}
	return map[string]any{
		"status": state, "replicas": desired, "ready": ready,
		"owner": owner, "revision": revision,
		"labels": metadata["labels"], "images": replicaSetImages(spec),
	}
}

func replicaSetImages(spec map[string]any) string {
	template, _ := spec["template"].(map[string]any)
	podSpec, _ := template["spec"].(map[string]any)
	containers, _ := podSpec["containers"].([]any)
	images := make([]string, 0, len(containers))
	for _, raw := range containers {
		container, _ := raw.(map[string]any)
		if image := mapString(container, "image", ""); image != "" {
			images = append(images, image)
		}
	}
	return strings.Join(images, ", ")
}

func intOfValue(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	case string:
		n, _ := strconv.Atoi(t)
		return n
	default:
		return 0
	}
}
