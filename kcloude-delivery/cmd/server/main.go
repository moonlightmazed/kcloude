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

// 应用交付模块：GitOps 应用、发布记录。默认端口 9009。
var resources = []*crud.Resource{
	{
		Name:          "gitops-apps",
		Table:         "delivery_gitops_apps",
		NameField:     "name",
		Search:        []string{"name", "repo", "path", "cluster", "sync", "health"},
		Filter:        []string{"cluster", "sync", "health"},
		Sort:          []string{"name", "updated", "cluster"},
		ClusterScoped: true,
		// appliedResources 是同步流程的内部记账，不对界面展示。
		Hidden:       []string{"appliedResources"},
		BeforeCreate: gitopsBeforeCreate,
		BeforeUpdate: gitopsBeforeUpdate,
		Actions: map[string]crud.ActionFunc{
			"diff":     gitopsDiffAction,
			"sync":     gitopsSyncAction,
			"rollback": gitopsRollbackAction,
		},
	},
	{
		Name:          "releases",
		Table:         "delivery_releases",
		NameField:     "app",
		Search:        []string{"app", "namespace", "cluster", "revision", "status", "operator"},
		Filter:        []string{"namespace", "cluster", "status", "strategy"},
		Sort:          []string{"app", "time", "namespace"},
		DefaultSort:   "time",
		DefaultOrder:  "descend",
		ClusterScoped: true,
		// 同一应用可以有多条发布记录，唯一性由 (集群, 命名空间, 应用, 版本号) 决定。
		IdentityFields: []string{"cluster", "namespace", "name", "revision"},
		ValidateCreate: releaseValidateCreate,
		BeforeCreate:   releaseBeforeCreate,
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			return fmt.Errorf("发布记录是历史存档，创建后不可修改")
		},
		Actions: map[string]crud.ActionFunc{
			"logs":     releaseLogsAction,
			"rollback": releaseRollbackAction,
			"pause":    releasePauseAction,
		},
	},
}

func start(_ *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	migrateReleaseIdentity(context.Background(), conn)
	startGitOpsAutoSync(conn)
	startReleaseReconcileLoop(conn)
	return nil
}

// migrateReleaseIdentity 把发布记录的唯一键从 (集群, 命名空间, 应用) 扩展为含版本号，
// 使同一应用可以保留多条发布历史；已存在的记录补一个遗留版本号，避免迁移时互相冲突。
func migrateReleaseIdentity(ctx context.Context, conn *sql.DB) {
	var expr string
	err := conn.QueryRowContext(ctx,
		"SELECT GENERATION_EXPRESSION FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'delivery_releases' AND COLUMN_NAME = 'identity_key'",
	).Scan(&expr)
	if err != nil || strings.Contains(strings.ToLower(expr), "revision") {
		return
	}
	if _, err := conn.ExecContext(ctx,
		"UPDATE `delivery_releases` SET data = JSON_SET(data, '$.revision', CONCAT('legacy-', id)) WHERE COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data, '$.revision')), '') = ''",
	); err != nil {
		logger.Printf("[delivery] 为历史发布记录补充版本号失败: %v", err)
		return
	}
	expression := crud.IdentityExpression([]string{"cluster", "namespace", "name", "revision"})
	if _, err := conn.ExecContext(ctx,
		"ALTER TABLE `delivery_releases` MODIFY COLUMN identity_key VARCHAR(768) GENERATED ALWAYS AS ("+expression+") STORED",
	); err != nil {
		logger.Printf("[delivery] 更新发布记录唯一键失败，同一应用仍只能保留一条发布记录: %v", err)
		return
	}
	logger.Printf("[delivery] 发布记录唯一键已更新为 (集群, 命名空间, 应用, 版本号)")
}

func main() {
	if err := crud.Serve("delivery", "127.0.0.1:9009", resources, start); err != nil {
		logger.Fatal(err)
	}
}
