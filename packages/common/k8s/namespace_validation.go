package k8s

import (
	"encoding/json"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
)

const containerDefaultResourceLimitAnnotation = "field.cattle.io/containerDefaultResourceLimit"

// ValidateContainerDefaultResourceLimit validates the Rancher namespace
// annotation field.cattle.io/containerDefaultResourceLimit. The annotation is
// a JSON object with cpuRequest/cpuLimit/memoryRequest/memoryLimit values;
// each quantity must be valid and non-negative, and request cannot exceed limit.
func ValidateContainerDefaultResourceLimit(annotations map[string]string) error {
	if len(annotations) == 0 {
		return nil
	}
	raw, ok := annotations[containerDefaultResourceLimitAnnotation]
	if !ok || strings.TrimSpace(raw) == "" {
		return nil
	}
	values := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return fmt.Errorf("%s 注解必须是 JSON 对象: %v", containerDefaultResourceLimitAnnotation, err)
	}
	parsed := map[string]resource.Quantity{}
	for key, value := range values {
		if value == nil {
			continue
		}
		text := strings.TrimSpace(fmt.Sprint(value))
		if text == "" || text == "<nil>" {
			continue
		}
		quantity, err := resource.ParseQuantity(text)
		if err != nil {
			return fmt.Errorf("%s.%s 资源量格式无效: %s", containerDefaultResourceLimitAnnotation, key, text)
		}
		if quantity.Sign() < 0 {
			return fmt.Errorf("%s.%s 资源量不能为负数", containerDefaultResourceLimitAnnotation, key)
		}
		switch key {
		case "cpuRequest", "cpuLimit", "memoryRequest", "memoryLimit":
			parsed[key] = quantity
		default:
			return fmt.Errorf("%s 包含不支持的字段 %s", containerDefaultResourceLimitAnnotation, key)
		}
	}
	for _, pair := range [][2]string{{"cpuRequest", "cpuLimit"}, {"memoryRequest", "memoryLimit"}} {
		request, hasRequest := parsed[pair[0]]
		limit, hasLimit := parsed[pair[1]]
		if hasRequest && hasLimit && request.Cmp(limit) > 0 {
			return fmt.Errorf("%s 中 %s 不能大于 %s", containerDefaultResourceLimitAnnotation, pair[0], pair[1])
		}
	}
	return nil
}
