package main

import (
	"context"
	"fmt"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

// 存储模块：存储卷、StorageClass、卷快照。默认端口 9004。
var resources = []*crud.Resource{
	{
		Name:      "volumes",
		Table:     "storage_volumes",
		NameField: "name",
		Search:    []string{"name", "namespace", "storageClass", "claim", "status"},
		Filter:    []string{"namespace", "cluster", "status", "storageClass"},
		Sort:      []string{"name", "created", "namespace", "cluster", "capacity"},
		Actions: map[string]crud.ActionFunc{
			// 扩容：传 capacity，例如 "50 Gi"。
			"expand": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				capacity, ok := a.Body["capacity"].(string)
				if !ok || capacity == "" {
					return nil, fmt.Errorf("缺少目标容量 capacity")
				}
				a.Current["capacity"] = capacity
				a.Current["status"] = "Bound"
				return a.Save(ctx)
			},
		},
	},
	{
		Name:      "classes",
		Table:     "storage_classes",
		NameField: "name",
		Search:    []string{"name", "provisioner"},
		Filter:    []string{"reclaimPolicy", "bindingMode"},
		Sort:      []string{"name", "volumes"},
		Numeric:   []string{"volumes"},
		Actions: map[string]crud.ActionFunc{
			"setDefault": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if _, err := a.DB.ExecContext(ctx, "UPDATE `storage_classes` SET data = JSON_SET(data, '$.isDefault', false)"); err != nil {
					return nil, err
				}
				a.Current["isDefault"] = true
				return a.Save(ctx)
			},
		},
	},
	{
		Name:      "snapshots",
		Table:     "storage_snapshots",
		NameField: "name",
		Search:    []string{"name", "namespace", "source", "status", "cluster"},
		Filter:    []string{"namespace", "cluster", "status"},
		Sort:      []string{"name", "created", "expires"},
		Actions: map[string]crud.ActionFunc{
			"restore": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["lastRestore"] = crud.Now()
				a.Current["lastRestoreResult"] = "成功"
				return a.Save(ctx)
			},
		},
	},
}

func main() {
	if err := crud.Serve("storage", "127.0.0.1:9004", resources, nil); err != nil {
		logger.Fatal(err)
	}
}
