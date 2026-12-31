package k8s

import "testing"

func TestValidateContainerDefaultResourceLimit(t *testing.T) {
	valid := map[string]string{"field.cattle.io/containerDefaultResourceLimit": `{"cpuRequest":"500m","cpuLimit":"1","memoryRequest":"256Mi","memoryLimit":"1Gi"}`}
	if err := ValidateContainerDefaultResourceLimit(valid); err != nil {
		t.Fatalf("valid annotation rejected: %v", err)
	}
	for name, raw := range map[string]string{
		"request over limit": `{"cpuRequest":"2","cpuLimit":"1"}`,
		"invalid quantity":   `{"memoryRequest":"abc"}`,
		"negative":           `{"memoryLimit":"-1Gi"}`,
		"unknown field":      `{"gpuLimit":"1"}`,
		"not object":         `[]`,
	} {
		if err := ValidateContainerDefaultResourceLimit(map[string]string{"field.cattle.io/containerDefaultResourceLimit": raw}); err == nil {
			t.Errorf("%s should be rejected", name)
		}
	}
}
