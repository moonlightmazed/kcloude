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
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			return validateSchedule(body, "巡检任务")
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			return validateSchedule(body, "巡检任务")
		},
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
				// 报告带上最近一次执行的逐项明细，而不是只有汇总数字。
				if details, ok := a.Current["lastDetails"].([]any); ok && len(details) > 0 {
					lines = append(lines, "---- 巡检明细 ----")
					for _, raw := range details {
						d, _ := raw.(map[string]any)
						mark := map[string]string{"passed": "通过", "warning": "警告", "failed": "失败"}[fmt.Sprint(d["status"])]
						lines = append(lines, fmt.Sprintf("[%s] %s · %s", fmt.Sprint(d["scope"]), mark, fmt.Sprint(d["detail"])))
					}
				} else {
					lines = append(lines, "尚无巡检明细，请先执行一次巡检")
				}
				return map[string]any{"name": name, "lines": lines}, nil
			},
			"run": runInspectionAction,
		},
	},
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
	if raw, has := body["retention"]; has && raw != nil {
		retention := strings.TrimSpace(fmt.Sprint(raw))
		if retention != "" && retention != "<nil>" && !strings.Contains(retention, "永久") && !strings.Contains(retention, "永不") && parseRetentionDays(retention) == 0 {
			return fmt.Errorf("保留期格式无法识别，请使用“7 天”“30d”“2 周”或“永久”")
		}
	}
	return nil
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
