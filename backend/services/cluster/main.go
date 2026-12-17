package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

func targetName(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// 集群模块：集群、节点、运维任务。默认端口 9001。
var resources = []*crud.Resource{
	{
		Name:      "clusters",
		Table:     "cluster_clusters",
		NameField: "name",
		Search:    []string{"name", "id", "provider", "region", "env"},
		Filter:    []string{"status", "env", "provider"},
		Sort:      []string{"name", "nodes", "readyNodes", "pods", "cpu", "mem", "disk", "updatedAt"},
		Numeric:   []string{"nodes", "readyNodes", "pods", "cpu", "mem", "disk"},
		Actions: map[string]crud.ActionFunc{
			"selfcheck": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				now := crud.Now()
				name := targetName(a.Current["name"])
				issues := []string{}
				if targetName(a.Current["status"]) != "Healthy" {
					issues = append(issues, "集群状态为 "+targetName(a.Current["status"]))
				}
				ready, total := 0, 0
				_, _ = fmt.Sscan(targetName(a.Current["readyNodes"]), &ready)
				_, _ = fmt.Sscan(targetName(a.Current["nodes"]), &total)
				if total > 0 && ready < total {
					issues = append(issues, fmt.Sprintf("节点就绪 %d/%d", ready, total))
				}
				a.Current["lastCheckAt"] = now
				a.Current["lastCheckResult"] = "通过"
				if len(issues) > 0 {
					a.Current["lastCheckResult"] = "需关注"
				}
				if _, err := a.Save(ctx); err != nil {
					return nil, err
				}
				return map[string]any{
					"cluster":   name,
					"result":    a.Current["lastCheckResult"],
					"issues":    issues,
					"checkedAt": now,
				}, nil
			},
			"upgrade": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				from := targetName(a.Current["version"])
				to, _ := a.Body["version"].(string)
				if to == "" {
					to = "v1.31.4"
				}
				if to == from {
					return nil, fmt.Errorf("集群 %s 当前已是 %s", targetName(a.Current["name"]), to)
				}
				a.Current["version"] = to
				a.Current["status"] = "Healthy"
				a.Current["updatedAt"] = crud.Now()
				out, err := a.Save(ctx)
				if err != nil {
					return nil, err
				}
				target := targetName(a.Current["name"])
				_, _ = a.Insert(ctx, "cluster_ops", "id", map[string]any{
					"id":        fmt.Sprintf("op-%d", time.Now().UnixNano()),
					"type":      "版本升级",
					"target":    target,
					"from":      from,
					"to":        to,
					"status":    "成功",
					"operator":  "admin",
					"startedAt": crud.Now(),
					"duration":  "1 分钟",
				})
				return out, nil
			},
		},
	},
	{
		Name:      "nodes",
		Table:     "cluster_nodes",
		NameField: "name",
		Search:    []string{"name", "ip", "cluster", "roles", "os"},
		Filter:    []string{"cluster", "status", "roles"},
		Sort:      []string{"name", "cluster", "status", "cpu", "mem", "pods", "podsMax"},
		Numeric:   []string{"cpu", "mem", "pods", "podsMax"},
		Actions: map[string]crud.ActionFunc{
			"cordon": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["taints"] = "node.kubernetes.io/unschedulable"
				a.Current["schedulable"] = false
				return a.Save(ctx)
			},
			"uncordon": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["taints"] = "无"
				a.Current["schedulable"] = true
				return a.Save(ctx)
			},
			"drain": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["pods"] = 0
				a.Current["cpu"] = 0
				a.Current["mem"] = 0
				a.Current["taints"] = "node.kubernetes.io/unschedulable"
				a.Current["schedulable"] = false
				return a.Save(ctx)
			},
		},
	},
	{
		Name:      "ops",
		Table:     "cluster_ops",
		NameField: "id",
		Search:    []string{"id", "type", "target", "operator", "status"},
		Filter:    []string{"status", "type", "target"},
		Sort:      []string{"id", "startedAt", "target"},
		Actions: map[string]crud.ActionFunc{
			"rerun": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["status"] = "运行中"
				a.Current["startedAt"] = crud.Now()
				a.Current["duration"] = "0 秒"
				return a.Save(ctx)
			},
		},
	},
}

func main() {
	if err := crud.Serve("cluster", "127.0.0.1:9001", resources, nil); err != nil {
		logger.Fatal(err)
	}
}

var _ = strings.TrimSpace
