package main

import (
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
		BeforeCreate:  gitopsBeforeCreate,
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
		ClusterScoped: true,
		BeforeCreate:  releaseBeforeCreate,
		Actions: map[string]crud.ActionFunc{
			"logs":     releaseLogsAction,
			"rollback": releaseRollbackAction,
			"pause":    releasePauseAction,
		},
	},
}

func main() {
	if err := crud.Serve("delivery", "127.0.0.1:9009", resources, nil); err != nil {
		logger.Fatal(err)
	}
}
