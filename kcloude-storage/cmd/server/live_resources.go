package main

import (
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app/server"
	"k8s.io/apimachinery/pkg/runtime/schema"

	kubeclient "kcloude/kcloude-common/k8s"
)

func registerLiveResources(h *server.Hertz) {
	kubeclient.RegisterLiveResource(h, kubeclient.LiveResourceConfig{
		Module: "storage", Resource: "persistent-volumes",
		GVR:  schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumes"},
		Kind: "PersistentVolume", Namespaced: false, Summary: persistentVolumeSummary,
	})
	kubeclient.RegisterLiveResource(h, kubeclient.LiveResourceConfig{
		Module: "storage", Resource: "snapshot-classes",
		GVR:  schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"},
		Kind: "VolumeSnapshotClass", Namespaced: false, Summary: snapshotClassSummary,
	})
}

func persistentVolumeSummary(object map[string]any, _ string) map[string]any {
	spec, _ := object["spec"].(map[string]any)
	status, _ := object["status"].(map[string]any)
	claim := "未绑定"
	if claimRef, ok := spec["claimRef"].(map[string]any); ok {
		namespace := fieldText(claimRef, "namespace", "")
		name := fieldText(claimRef, "name", "")
		if name != "" {
			claim = namespace + "/" + name
		}
	}
	capacity := ""
	if resources, ok := spec["capacity"].(map[string]any); ok {
		capacity = fieldText(resources, "storage", "")
	}
	accessModes := stringSliceText(spec["accessModes"])
	volumeSource := ""
	if csi, ok := spec["csi"].(map[string]any); ok {
		volumeSource = "CSI:" + fieldText(csi, "driver", "")
	} else {
		for key := range spec {
			if strings.HasPrefix(key, "hostPath") || strings.HasPrefix(key, "local") || strings.HasPrefix(key, "nfs") {
				volumeSource = key
				break
			}
		}
	}
	return map[string]any{
		"status": fieldText(status, "phase", "Pending"), "capacity": capacity,
		"accessModes": accessModes, "claim": claim, "reclaimPolicy": fieldText(spec, "persistentVolumeReclaimPolicy", ""),
		"storageClass": fieldText(spec, "storageClassName", ""), "volumeMode": fieldText(spec, "volumeMode", "Filesystem"),
		"volumeSource": volumeSource,
	}
}

func snapshotClassSummary(object map[string]any, _ string) map[string]any {
	return map[string]any{
		"driver":         fieldText(object, "driver", ""),
		"deletionPolicy": fieldText(object, "deletionPolicy", ""),
		"parameters":     object["parameters"],
	}
}

func stringSliceText(value any) string {
	switch list := value.(type) {
	case []any:
		parts := make([]string, 0, len(list))
		for _, item := range list {
			parts = append(parts, fmt.Sprint(item))
		}
		return strings.Join(parts, ", ")
	case []string:
		return strings.Join(list, ", ")
	default:
		return ""
	}
}
