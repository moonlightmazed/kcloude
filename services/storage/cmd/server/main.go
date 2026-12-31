package main

import (
	"database/sql"

	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

// 存储模块：存储卷、StorageClass、卷快照。默认端口 9004。
var resources = []*crud.Resource{
	{
		Name:          "volumes",
		Table:         "storage_volumes",
		NameField:     "name",
		Search:        []string{"name", "namespace", "storageClass", "claim", "status"},
		Filter:        []string{"namespace", "cluster", "status", "storageClass"},
		Sort:          []string{"name", "created", "namespace", "cluster", "capacity"},
		ClusterScoped: true,
		BeforeCreate:  volumeBeforeCreate,
		BeforeUpdate:  volumeBeforeUpdate,
		BeforeDelete:  volumeBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			// 扩容：传 capacity，例如 "50 Gi"。
			"expand": expandVolumeAction,
		},
	},
	{
		Name:          "classes",
		Table:         "storage_classes",
		NameField:     "name",
		Search:        []string{"name", "provisioner"},
		Filter:        []string{"reclaimPolicy", "bindingMode", "cluster"},
		Sort:          []string{"name", "volumes"},
		Numeric:       []string{"volumes"},
		ClusterScoped: true,
		BeforeCreate:  classBeforeCreate,
		BeforeUpdate:  classBeforeUpdate,
		BeforeDelete:  classBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"setDefault": setDefaultClassAction,
		},
	},
	{
		Name:          "snapshots",
		Table:         "storage_snapshots",
		NameField:     "name",
		Search:        []string{"name", "namespace", "source", "status", "cluster"},
		Filter:        []string{"namespace", "cluster", "status"},
		Sort:          []string{"name", "created", "expires"},
		ClusterScoped: true,
		BeforeCreate:  snapshotBeforeCreate,
		BeforeUpdate:  snapshotBeforeUpdate,
		BeforeDelete:  snapshotBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"restore": restoreSnapshotAction,
		},
	},
}

func main() {
	if err := crud.Serve("storage", "127.0.0.1:9004", resources, start); err != nil {
		logger.Fatal(err)
	}
}

func start(h *server.Hertz, _ *crud.Registry, _ *sql.DB) error {
	registerLiveResources(h)
	return nil
}
