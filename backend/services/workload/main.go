package main

import (
	"context"
	"fmt"
	"strconv"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

func intOf(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}

// scaleAction 把副本数设为 replicas，并同步 status/updated 字段。
func scaleAction(min int) crud.ActionFunc {
	return func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
		n, ok := crud.Int(a.Body, "replicas")
		if !ok {
			return nil, fmt.Errorf("缺少副本数 replicas")
		}
		if n < min {
			return nil, fmt.Errorf("副本数不能小于 %d", min)
		}
		if n > 1000 {
			return nil, fmt.Errorf("副本数不能大于 1000")
		}
		a.Current["replicas"] = fmt.Sprintf("%d/%d", n, n)
		if _, ok := a.Current["status"]; ok {
			a.Current["status"] = "Running"
		}
		if _, ok := a.Current["updated"]; ok {
			a.Current["updated"] = crud.Now()
		}
		return a.Save(ctx)
	}
}

func restartAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	a.Current["status"] = "Running"
	if _, ok := a.Current["updated"]; ok {
		a.Current["updated"] = crud.Now()
	}
	if _, ok := a.Current["restarts"]; ok {
		a.Current["restarts"] = 0
	}
	if _, ok := a.Current["age"]; ok {
		a.Current["age"] = "刚刚"
	}
	if _, ok := a.Current["ready"]; ok {
		if desired, ok2 := a.Current["desired"]; ok2 {
			a.Current["ready"] = desired
		}
	}
	return a.Save(ctx)
}

// rollbackAction 把记录标记为回滚完成；可传 revision 覆盖当前版本。
func rollbackAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if rev, ok := a.Body["revision"].(string); ok && rev != "" {
		a.Current["revision"] = rev
	}
	if _, ok := a.Current["status"]; ok {
		a.Current["status"] = "Running"
	}
	if _, ok := a.Current["updated"]; ok {
		a.Current["updated"] = crud.Now()
	}
	return a.Save(ctx)
}

func logsAction(lines []string) crud.ActionFunc {
	return func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
		name := fmt.Sprint(a.Current["name"])
		if name == "<nil>" || name == "" {
			name = a.Resource
		}
		out := map[string]any{"name": name, "lines": lines}
		return out, nil
	}
}

// 工作负载模块：Deployment、Pod、StatefulSet、DaemonSet、Job、CronJob、Helm 应用。默认端口 9002。
var resources = []*crud.Resource{
	{
		Name:      "deployments",
		Table:     "workload_deployments",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "image", "status"},
		Filter:    []string{"namespace", "cluster", "status"},
		Sort:      []string{"name", "updated", "namespace", "cluster"},
		Actions: map[string]crud.ActionFunc{
			"scale":    scaleAction(0),
			"restart":  restartAction,
			"rollback": rollbackAction,
			"image": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				img, ok := a.Body["image"].(string)
				if !ok || img == "" {
					return nil, fmt.Errorf("缺少镜像地址 image")
				}
				a.Current["image"] = img
				a.Current["status"] = "Updating"
				a.Current["updated"] = crud.Now()
				return a.Save(ctx)
			},
			"logs": logsAction([]string{
				"2026-12-17 22:10:01 INFO starting service",
				"2026-12-17 22:10:02 INFO health check ok",
				"2026-12-17 22:10:05 INFO request handled path=/api/v1/items status=200",
			}),
		},
	},
	{
		Name:      "pods",
		Table:     "workload_pods",
		NameField: "name",
		Search:    []string{"name", "namespace", "node", "ip", "image", "status"},
		Filter:    []string{"namespace", "node", "status"},
		Sort:      []string{"name", "restarts", "namespace", "node"},
		Numeric:   []string{"restarts"},
		Actions: map[string]crud.ActionFunc{
			"restart": restartAction,
			"logs": logsAction([]string{
				"2026-12-17 22:08:01.211 INFO GET /healthz 200 2ms",
				"2026-12-17 22:08:03.112 WARN redis pool exhausted, waiting 120ms",
				"2026-12-17 22:08:05.300 INFO request completed",
			}),
			"terminal": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				return map[string]any{
					"pod":    fmt.Sprint(a.Current["name"]),
					"output": []string{"$ id", "uid=0(root) gid=0(root) groups=0(root)", "$ hostname", fmt.Sprint(a.Current["name"]), "$"},
				}, nil
			},
		},
	},
	{
		Name:      "statefulsets",
		Table:     "workload_statefulsets",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "image", "status"},
		Filter:    []string{"namespace", "cluster", "status"},
		Sort:      []string{"name", "namespace", "cluster"},
		Actions: map[string]crud.ActionFunc{
			"scale":   scaleAction(0),
			"restart": restartAction,
		},
	},
	{
		Name:      "daemonsets",
		Table:     "workload_daemonsets",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "image", "status"},
		Filter:    []string{"namespace", "cluster", "status"},
		Sort:      []string{"name", "namespace", "cluster"},
		Actions: map[string]crud.ActionFunc{
			"restart": restartAction,
		},
	},
	{
		Name:      "jobs",
		Table:     "workload_jobs",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "status"},
		Filter:    []string{"namespace", "cluster", "status"},
		Sort:      []string{"name", "startedAt", "namespace"},
		Actions: map[string]crud.ActionFunc{
			"logs": logsAction([]string{
				"2026-12-17 22:00:01 INFO job started",
				"2026-12-17 22:00:05 INFO processed records=128",
				"2026-12-17 22:00:06 INFO job finished successfully",
			}),
			"rerun": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["status"] = "Running"
				a.Current["startedAt"] = crud.Now()
				a.Current["duration"] = "进行中"
				if _, ok := a.Current["completions"]; ok {
					a.Current["completions"] = "0/1"
				}
				return a.Save(ctx)
			},
		},
	},
	{
		Name:      "cronjobs",
		Table:     "workload_cronjobs",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "schedule", "status"},
		Filter:    []string{"namespace", "cluster", "status"},
		Sort:      []string{"name", "lastRun", "namespace"},
		Actions: map[string]crud.ActionFunc{
			"trigger": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["lastRun"] = crud.Now()
				if _, ok := a.Current["status"]; ok {
					a.Current["status"] = "Active"
				}
				return a.Save(ctx)
			},
			"toggle": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if fmt.Sprint(a.Current["status"]) == "Suspended" {
					a.Current["status"] = "Active"
					a.Current["suspend"] = false
				} else {
					a.Current["status"] = "Suspended"
					a.Current["suspend"] = true
				}
				return a.Save(ctx)
			},
		},
	},
	{
		Name:      "helm-apps",
		Table:     "workload_helm_apps",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "chart", "status", "repo"},
		Filter:    []string{"namespace", "cluster", "status"},
		Sort:      []string{"name", "updated", "namespace"},
		Actions: map[string]crud.ActionFunc{
			"upgrade": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if v, ok := a.Body["version"].(string); ok && v != "" {
					a.Current["version"] = v
				}
				a.Current["status"] = "deployed"
				a.Current["updated"] = crud.Now()
				return a.Save(ctx)
			},
			"rollback": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if v, ok := a.Body["version"].(string); ok && v != "" {
					a.Current["version"] = v
				}
				a.Current["status"] = "deployed"
				a.Current["updated"] = crud.Now()
				return a.Save(ctx)
			},
			"uninstall": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if err := a.Delete(ctx); err != nil {
					return nil, err
				}
				return map[string]any{"deleted": true, "_id": a.ID}, nil
			},
		},
	},
}

func main() {
	if err := crud.Serve("workload", "127.0.0.1:9002", resources, nil); err != nil {
		logger.Fatal(err)
	}
}
