package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"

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
		Actions: map[string]crud.ActionFunc{
			"run":     runBackupAction,
			"restore": restoreBackupAction,
			"toggle":  toggleBackupAction,
		},
	},
	{
		Name:          "inspections",
		Table:         "ops_inspections",
		NameField:     "name",
		Search:        []string{"name", "cluster", "status"},
		Filter:        []string{"cluster", "status"},
		Sort:          []string{"name", "lastRun", "cluster"},
		ClusterScoped: true,
		Actions: map[string]crud.ActionFunc{
			"report": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				name := fmt.Sprint(a.Current["name"])
				cluster := fmt.Sprint(a.Current["cluster"])
				lastRun := fmt.Sprint(a.Current["lastRun"])
				duration := fmt.Sprint(a.Current["duration"])
				status := fmt.Sprint(a.Current["status"])
				lines := []string{
					fmt.Sprintf("巡检任务: %s", name),
					fmt.Sprintf("目标集群: %s · 最近执行: %s · 耗时: %s · 状态: %s", cluster, lastRun, duration, status),
					fmt.Sprintf("检查汇总: 通过 %v 项，警告 %v 项，失败 %v 项", a.Current["passed"], a.Current["warnings"], a.Current["failed"]),
				}
				failed, _ := crud.Int(a.Current, "failed")
				warnings, _ := crud.Int(a.Current, "warnings")
				switch {
				case failed > 0:
					lines = append(lines, fmt.Sprintf("结论: 存在 %d 项失败，请优先处理失败项后重新执行巡检。", failed))
				case warnings > 0:
					lines = append(lines, fmt.Sprintf("结论: 存在 %d 项警告，建议安排时间排查。", warnings))
				default:
					lines = append(lines, "结论: 所有巡检项通过。")
				}
				return map[string]any{"name": name, "lines": lines}, nil
			},
			"run": runInspectionAction,
		},
	},
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	cacheClient := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	startInspectionScheduler(conn, cacheClient)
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
