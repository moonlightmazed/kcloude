package main

import (
	"context"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

// 应用交付模块：GitOps 应用、发布记录。默认端口 9009。
var resources = []*crud.Resource{
	{
		Name:      "gitops-apps",
		Table:     "delivery_gitops_apps",
		NameField: "name",
		Search:    []string{"name", "repo", "path", "cluster", "sync", "health"},
		Filter:    []string{"cluster", "sync", "health"},
		Sort:      []string{"name", "updated", "cluster"},
		Actions: map[string]crud.ActionFunc{
			"sync": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if rev, ok := a.Body["revision"].(string); ok && rev != "" {
					a.Current["revision"] = rev
				}
				a.Current["sync"] = "Synced"
				a.Current["health"] = "Healthy"
				a.Current["updated"] = crud.Now()
				return a.Save(ctx)
			},
			"rollback": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if rev, ok := a.Body["revision"].(string); ok && rev != "" {
					a.Current["revision"] = rev
				}
				a.Current["sync"] = "Synced"
				a.Current["health"] = "Healthy"
				a.Current["updated"] = crud.Now()
				return a.Save(ctx)
			},
		},
	},
	{
		Name:      "releases",
		Table:     "delivery_releases",
		NameField: "app",
		Search:    []string{"app", "namespace", "cluster", "revision", "status", "operator"},
		Filter:    []string{"namespace", "cluster", "status", "strategy"},
		Sort:      []string{"app", "time", "namespace"},
		Actions: map[string]crud.ActionFunc{
			"rollback": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["status"] = "已回滚"
				a.Current["progress"] = "100%"
				a.Current["time"] = crud.Now()
				return a.Save(ctx)
			},
			"pause": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if a.Current["status"] == "已暂停" {
					a.Current["status"] = "发布中"
				} else {
					a.Current["status"] = "已暂停"
				}
				return a.Save(ctx)
			},
		},
	},
}

func main() {
	if err := crud.Serve("delivery", "127.0.0.1:9009", resources, nil); err != nil {
		logger.Fatal(err)
	}
}
