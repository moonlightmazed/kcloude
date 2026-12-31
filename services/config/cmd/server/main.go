package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app/server"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
)

func diffValue(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// configDiff 对比 ConfigMap 的上一版本快照与集群中的当前内容。
// 快照只存在于通过平台编辑过的 ConfigMap；由集群同步而来的 ConfigMap 没有历史版本，不做伪造对比。
func configDiff(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := fieldText(a.Current, "name", "")
	previous, hasSnapshot := a.Current["previous"].(map[string]any)
	if !hasSnapshot {
		return map[string]any{
			"name":    name,
			"changes": []map[string]any{},
			"lines":   []string{"该 ConfigMap 没有历史版本快照：仅通过平台编辑过的 ConfigMap 会保留上一版本，用于对比编辑前后的差异"},
		}, nil
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, fieldText(a.Current, "cluster", ""))
	if err != nil {
		return nil, err
	}
	cm, err := clients.Kube.CoreV1().ConfigMaps(fieldText(a.Current, "namespace", "default")).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 ConfigMap 失败: %w", err)
	}
	current := make(map[string]any, len(cm.Data))
	for key, val := range cm.Data {
		current[key] = val
	}
	fieldSet := map[string]bool{}
	for key := range current {
		fieldSet[key] = true
	}
	for key := range previous {
		fieldSet[key] = true
	}
	keys := make([]string, 0, len(fieldSet))
	for key := range fieldSet {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	changes := make([]map[string]any, 0)
	lines := []string{
		fmt.Sprintf("--- %s（上一版本，共 %d 个键）", name, len(previous)),
		fmt.Sprintf("+++ %s（当前版本，共 %d 个键）", name, len(current)),
	}
	for _, key := range keys {
		before := diffValue(previous[key])
		after := diffValue(current[key])
		if before == after {
			continue
		}
		mark := "~"
		if _, existed := previous[key]; !existed {
			mark = "+"
		} else if _, exists := current[key]; !exists {
			mark = "-"
		}
		changes = append(changes, map[string]any{"key": key, "op": mark, "before": previous[key], "after": current[key]})
		lines = append(lines, fmt.Sprintf("%s %s", mark, key))
	}
	if len(changes) == 0 {
		lines = append(lines, "（无差异）")
	}
	return map[string]any{
		"name":     name,
		"current":  current,
		"previous": previous,
		"changes":  changes,
		"lines":    lines,
	}, nil
}

func floatOf(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case json.Number:
		f, _ := t.Float64()
		return f
	case string:
		s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(t), "%"))
		f, _ := strconv.ParseFloat(s, 64)
		return f
	}
	return 0
}

func intOf(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(t))
		return n
	}
	return 0
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	registerLiveResources(h)
	registerGatekeeperResources(h)
	h.GET("/api/config/project-resources", projectResourcesListHandler)
	h.POST("/api/config/project-resources", projectResourcesCreateHandler)
	h.PUT("/api/config/project-resources/:kind/:namespace/:name", projectResourcesItemHandler)
	h.DELETE("/api/config/project-resources/:kind/:namespace/:name", projectResourcesItemHandler)
	h.POST("/api/config/serviceaccounts/token", serviceAccountTokenHandler)
	return nil
}

// 配置模块：ConfigMap、Secret、HPA。默认端口 9005。
var resources = []*crud.Resource{
	{
		Name:          "configmaps",
		Table:         "config_configmaps",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "usedBy"},
		Filter:        []string{"namespace", "cluster"},
		Sort:          []string{"name", "updated", "namespace"},
		ClusterScoped: true,
		// data/previous 中保存了 ConfigMap 的完整内容与上一版本快照，只在接口响应中隐藏。
		Hidden:       []string{"data", "binaryData", "previous"},
		BeforeCreate: configMapBeforeCreate,
		BeforeUpdate: configMapBeforeUpdate,
		BeforeDelete: configMapBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"diff": configDiff,
			"data": configMapDataAction,
		},
	},
	{
		Name:          "secrets",
		Table:         "config_secrets",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "type"},
		Filter:        []string{"namespace", "cluster", "type"},
		Sort:          []string{"name", "updated", "namespace"},
		ClusterScoped: true,
		Hidden:        []string{"data", "stringData"},
		BeforeCreate:  secretBeforeCreate,
		BeforeUpdate:  secretBeforeUpdate,
		BeforeDelete:  secretBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"values":     secretValuesAction,
			"references": secretReferencesAction,
		},
	},
	{
		Name:          "hpas",
		Table:         "config_hpas",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "target", "status"},
		Filter:        []string{"namespace", "cluster", "status"},
		Sort:          []string{"name", "current", "min", "max", "namespace"},
		Numeric:       []string{"current", "min", "max"},
		ClusterScoped: true,
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			return hpaBeforeUpdate(ctx, 0, map[string]any{}, body)
		},
		BeforeUpdate: hpaBeforeUpdate,
		// 从集群同步而来的 HPA 在删除时同时删除集群对象，避免只删平台记录。
		BeforeDelete: deleteKubeHPA,
	},
}

func main() {
	if err := crud.Serve("config", "127.0.0.1:9005", resources, start); err != nil {
		logger.Fatal(err)
	}
}
