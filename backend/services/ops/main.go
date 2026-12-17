package main

import (
	"context"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

// 运维模块：备份策略、巡检任务。默认端口 9008。
var resources = []*crud.Resource{
	{
		Name:      "backups",
		Table:     "ops_backups",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "status"},
		Filter:    []string{"namespace", "cluster", "status"},
		Sort:      []string{"name", "lastBackup", "nextBackup", "cluster"},
		Actions: map[string]crud.ActionFunc{
			// 立即备份：更新时间并记下最近一次执行结果。
			"run": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				now := crud.Now()
				a.Current["lastBackup"] = now
				a.Current["lastResult"] = "成功"
				a.Current["lastRunAt"] = now
				if _, ok := a.Current["status"]; ok {
					a.Current["status"] = "Active"
				}
				return a.Save(ctx)
			},
			"restore": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				now := crud.Now()
				a.Current["lastRestore"] = now
				a.Current["lastRestoreResult"] = "成功"
				return a.Save(ctx)
			},
			"toggle": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if a.Current["status"] == "Paused" {
					a.Current["status"] = "Active"
				} else {
					a.Current["status"] = "Paused"
				}
				return a.Save(ctx)
			},
		},
	},
	{
		Name:      "inspections",
		Table:     "ops_inspections",
		NameField: "name",
		Search:    []string{"name", "cluster", "status"},
		Filter:    []string{"cluster", "status"},
		Sort:      []string{"name", "lastRun", "cluster"},
		Actions: map[string]crud.ActionFunc{
			"run": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["lastRun"] = crud.Now()
				a.Current["duration"] = "12 秒"
				a.Current["status"] = "完成"
				return a.Save(ctx)
			},
		},
	},
}

func main() {
	if err := crud.Serve("ops", "127.0.0.1:9008", resources, nil); err != nil {
		logger.Fatal(err)
	}
}
