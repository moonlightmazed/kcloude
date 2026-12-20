package k8s

import (
	"context"
	"encoding/json"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// ListTyped 通过 dynamic 客户端列出指定 GVR 的对象，并转换为业务侧结构体。
// clusterScoped=true 时按集群级资源查询，否则查询全部命名空间。
func ListTyped[T any](ctx context.Context, dyn dynamic.Interface, gvr schema.GroupVersionResource, clusterScoped bool) ([]T, error) {
	var list *unstructured.UnstructuredList
	var err error
	if clusterScoped {
		list, err = dyn.Resource(gvr).List(ctx, metav1.ListOptions{})
	} else {
		list, err = dyn.Resource(gvr).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	}
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(list.Items))
	for _, item := range list.Items {
		raw, err := json.Marshal(item.Object)
		if err != nil {
			return nil, fmt.Errorf("序列化资源失败: %w", err)
		}
		var target T
		if err := json.Unmarshal(raw, &target); err != nil {
			return nil, fmt.Errorf("解析资源失败: %w", err)
		}
		out = append(out, target)
	}
	return out, nil
}
