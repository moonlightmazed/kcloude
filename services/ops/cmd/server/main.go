package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/robfig/cron/v3"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/response"
)

// 运维模块：备份策略、巡检任务。默认端口 9008。
var resources = []*crud.Resource{
	{
		Name:          "backups",
		Table:         "ops_backups",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "status"},
		Filter:        []string{"namespace", "cluster", "status"},
		Sort:          []string{"name", "lastBackup", "nextBackup", "cluster"},
		ClusterScoped: true,
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			return validateSchedule(body, "备份策略")
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			return validateSchedule(body, "备份策略")
		},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			normalizeVolumeBackupBody(body)
			body["generation"] = 1
			body["observedGeneration"] = 0
			body["conditions"] = []any{map[string]any{"type": "Ready", "status": "False", "reason": "Pending", "message": "等待首次备份"}}
			body["nextSnapshotAt"] = nextBackupTime(crud.TextField(body, "schedule"))
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			normalizeVolumeBackupBody(body)
			gen, _ := crud.Int(current, "generation")
			body["generation"] = gen + 1
			body["nextSnapshotAt"] = nextBackupTime(crud.TextField(body, "schedule"))
			return nil
		},
		Actions: map[string]crud.ActionFunc{
			"run":     runBackupAction,
			"restore": restoreBackupAction,
			"toggle":  toggleBackupAction,
		},
	},
	resourceSetResource(),
	platformBackupResource(),
	platformRestoreResource(),
	scanProfileResource(),
	clusterScanResource(),
	scanReportResource(),
}

// validateSchedule 校验请求体中的 cron 表达式与保留期，避免保存永远无法触发的计划。
func validateSchedule(body map[string]any, label string) error {
	if raw, has := body["schedule"]; has && raw != nil {
		schedule := strings.TrimSpace(fmt.Sprint(raw))
		if schedule == "" || schedule == "<nil>" {
			return fmt.Errorf("%s的调度表达式不能为空", label)
		}
		if _, err := cron.ParseStandard(schedule); err != nil {
			return fmt.Errorf("%s的调度表达式无效（请使用 5 段 cron，如 0 2 * * *）: %v", label, err)
		}
	}
	if raw, has := body["retentionCount"]; has && raw != nil {
		count, ok := crud.Int(body, "retentionCount")
		if !ok || count < 1 {
			return fmt.Errorf("retentionCount 必须是正整数")
		}
	}
	return nil
}

func normalizeVolumeBackupBody(body map[string]any) {
	if _, exists := body["retentionCount"]; !exists || body["retentionCount"] == nil {
		body["retentionCount"] = 10
	}
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	cacheClient := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	opsCache = cacheClient
	opsDB = conn
	if err := ensurePlatformBackupSchema(context.Background(), conn); err != nil {
		return err
	}
	if err := ensureBuiltinResourceSets(context.Background(), conn); err != nil {
		return err
	}
	if err := ensureBuiltinScanBenchmarks(context.Background(), conn); err != nil {
		return err
	}
	startBackupScheduler(conn, cacheClient)
	startPlatformBackupWorker(conn, cacheClient)
	startClusterScanSyncLoop(conn)
	h.GET("/internal/maintenance", func(ctx context.Context, c *app.RequestContext) {
		var count int
		_ = conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `ops_platform_restores` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) = 'Reconciling'").Scan(&count)
		response.OK(c, map[string]any{"maintenance": count > 0})
	})
	h.POST("/api/ops/cis/install", cisInstallHandler(conn))
	h.GET("/api/ops/scan-benchmarks", scanBenchmarksHandler(conn))
	h.POST("/api/ops/scan-benchmarks/custom", scanBenchmarkCustomHandler(conn))
	h.GET("/api/ops/platform-backups/:id/files", platformBackupFilesHandler(conn))
	h.GET("/api/ops/platform-backups/storage/browse", platformStorageBrowseHandler(conn))
	h.GET("/api/ops/backup-repository", func(ctx context.Context, c *app.RequestContext) {
		rows, err := conn.QueryContext(ctx, "SELECT data FROM `ops_backups`")
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取备份策略失败")
			logger.Printf("[ops] backup repository: %v", err)
			return
		}
		defer rows.Close()
		count := 0
		total := 0.0
		clusters := []string{}
		seen := map[string]bool{}
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				continue
			}
			data := map[string]any{}
			if err := json.Unmarshal(raw, &data); err != nil {
				continue
			}
			count++
			if cluster := fmt.Sprint(data["cluster"]); cluster != "<nil>" && cluster != "" && !seen[cluster] {
				seen[cluster] = true
				clusters = append(clusters, cluster)
			}
			total += parseSizeGiB(fmt.Sprint(data["size"]))
		}
		sort.Strings(clusters)
		response.OK(c, map[string]any{
			"strategyCount": count,
			"clusters":      clusters,
			"totalSize":     total,
			"location":      config.Get("BACKUP_REPO_URL", "未配置"),
		})
	})
	return nil
}

func main() {
	if err := crud.Serve("ops", "127.0.0.1:9008", resources, start); err != nil {
		logger.Fatal(err)
	}
}
