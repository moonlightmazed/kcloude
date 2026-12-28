package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

// Fleet 模块：管理 Fleet 组件、GitRepo、Bundle、BundleDeployment 与 ClusterGroup。
var resources = []*crud.Resource{
	fleetSettingsResource(),
	{
		Name:           "cluster-cleanup",
		InternalOnly:   true,
		ClusterScoped:  true,
		ClusterField:   "cluster",
		ClusterCleanup: cleanupFleetCluster,
	},
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	fleetDB = conn
	recoverInterruptedFleetJobs(context.Background(), conn)
	registerFleetRoutes(h)
	registerFleetClusterInternalRoutes(h)
	startFleetTokenRenewLoop()
	startFleetCleanupReconcileLoop(conn)
	return nil
}

func mapString(values map[string]any, key, fallback string) string {
	if value, ok := values[key]; ok && value != nil {
		text := strings.TrimSpace(fmt.Sprint(value))
		if text != "" && text != "<nil>" {
			return text
		}
	}
	return fallback
}

func main() {
	if err := crud.Serve("fleet", "127.0.0.1:9012", resources, start); err != nil {
		logger.Fatal(err)
	}
}
