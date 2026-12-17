package main

import (
	"context"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/search"
)

// 可观测性模块：告警规则、告警事件、日志。默认端口 9007。
// 配置 ES_URL 后，日志检索优先走 Elasticsearch，失败或无配置时回退 MySQL。
func main() {
	es := search.New(config.Get("ES_URL", ""), config.Get("ES_INDEX", "kcloudde-logs"))

	resources := []*crud.Resource{
		{
			Name:      "alert-rules",
			Table:     "observability_alert_rules",
			NameField: "name",
			Search:    []string{"name", "cluster", "expr", "severity", "channel", "status"},
			Filter:    []string{"cluster", "severity", "status"},
			Sort:      []string{"name", "lastTriggered", "severity"},
			Actions: map[string]crud.ActionFunc{
				"silence": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
					a.Current["status"] = "Normal"
					a.Current["silencedUntil"] = crud.Now()
					return a.Save(ctx)
				},
			},
		},
		{
			Name:      "alert-events",
			Table:     "observability_alert_events",
			NameField: "id",
			Search:    []string{"rule", "target", "cluster", "severity", "status", "value"},
			Filter:    []string{"status", "severity", "cluster"},
			Sort:      []string{"time", "id", "severity"},
			Numeric:   []string{"id"},
			Actions: map[string]crud.ActionFunc{
				"silence": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
					a.Current["status"] = "Resolved"
					a.Current["silencedUntil"] = crud.Now()
					return a.Save(ctx)
				},
				"ack": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
					a.Current["acked"] = true
					a.Current["ackAt"] = crud.Now()
					if a.Current["status"] == "Firing" {
						a.Current["status"] = "Resolved"
					}
					return a.Save(ctx)
				},
			},
		},
		{
			Name:      "logs",
			Table:     "observability_logs",
			NameField: "pod",
			Search:    []string{"pod", "level", "msg", "time"},
			Filter:    []string{"level", "pod"},
			Sort:      []string{"time"},
			ExternalList: func(ctx context.Context, q crud.ListQuery) (crud.ListResult, bool, error) {
				if es == nil {
					return crud.ListResult{}, false, nil
				}
				// 精确筛选条件较多时直接走 MySQL，避免在 ES 侧维护过多查询分支。
				if len(q.Filters) > 0 {
					return crud.ListResult{}, false, nil
				}
				rows, total, err := es.SearchLogs(ctx, q.Keyword, (q.Page-1)*q.PageSize, q.PageSize)
				if err != nil {
					return crud.ListResult{}, false, err
				}
				return crud.ListResult{Rows: rows, Total: total}, true, nil
			},
		},
	}

	if err := crud.Serve("observability", "127.0.0.1:9007", resources, nil); err != nil {
		logger.Fatal(err)
	}
}
