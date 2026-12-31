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

func ensureFleetCleanupTasksTable(ctx context.Context, conn *sql.DB) error {
	_, err := conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS `fleet_cleanup_tasks` ("+
		"id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,"+
		"name VARCHAR(255) NOT NULL DEFAULT '',"+
		"data JSON NOT NULL,"+
		"created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,"+
		"updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,"+
		"identity_key VARCHAR(768) GENERATED ALWAYS AS (CONCAT_WS('/', name)) STORED,"+
		"PRIMARY KEY (id),"+
		"KEY idx_name (name),"+
		"UNIQUE KEY uniq_identity (identity_key)"+
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci")
	return err
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	fleetDB = conn
	if err := ensureFleetCleanupTasksTable(context.Background(), conn); err != nil {
		return fmt.Errorf("初始化 fleet_cleanup_tasks 表失败: %w", err)
	}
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
