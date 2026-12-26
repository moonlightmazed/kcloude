package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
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

func metricUnit(string) string {
	// 自动扩缩容统一指标均为占用率（CPU占用率、内存占用率、IO读取占用），单位为 %。
	return "%"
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

func clampReplicas(v, minV, maxV int) int {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

// evaluateHPA 按配置的多指标阈值评估扩缩容：
// 任意指标当前值超过阈值时，把副本数调整为命中规则中最大的目标副本数；
// 未超过阈值时保持当前副本并将状态置为 Stable。
// 没有真实采集数据的指标（例如 IO，或 metrics-server 未安装时的 CPU/内存）会被跳过并说明原因，
// 绝不使用表单里的静态填值触发扩缩容。
func evaluateHPA(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := fmt.Sprint(a.Current["name"])
	from := intOf(a.Current["current"])
	if live, ok := liveTargetReplicas(ctx, a.Current); ok {
		// 以集群中的真实副本数为准，避免数据库里的 current 与集群不一致时算出错误结果。
		from = live
	}
	minV := intOf(a.Current["min"])
	maxV := intOf(a.Current["max"])
	if minV < 1 || maxV < minV {
		return nil, fmt.Errorf("HPA 副本范围无效：要求 1 <= min <= max")
	}
	rawMetrics, _ := a.Current["metrics"].([]any)
	reasons := make([]string, 0)
	skipped := make([]string, 0)
	desired := 0
	for _, raw := range rawMetrics {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if enabled, ok := m["enabled"].(bool); ok && !enabled {
			continue
		}
		metricType := strings.TrimSpace(fmt.Sprint(m["type"]))
		if metricType == "" || metricType == "<nil>" {
			continue
		}
		realVal, hasReal := collectHPAMetric(ctx, a.Current, metricType)
		if !hasReal {
			skipped = append(skipped, metricType)
			continue
		}
		m["current"] = realVal
		current := floatOf(m["current"])
		threshold := floatOf(m["threshold"])
		target := intOf(m["target"])
		if threshold <= 0 || target <= 0 {
			continue
		}
		if current > threshold {
			clamped := clampReplicas(target, minV, maxV)
			reasons = append(reasons, fmt.Sprintf("%s 当前 %.1f%s 超过阈值 %.1f%s，目标 %d 副本", metricType, current, metricUnit(metricType), threshold, metricUnit(metricType), clamped))
			if clamped > desired {
				desired = clamped
			}
		}
	}
	now := crud.Now()
	stableReason := "所有指标未超过阈值"
	if len(skipped) > 0 {
		stableReason = "以下指标暂无真实采集数据，未参与评估: " + strings.Join(skipped, "、")
	}
	result := map[string]any{
		"name":        name,
		"from":        from,
		"evaluatedAt": now,
		"triggered":   len(reasons) > 0,
		"reasons":     reasons,
		"skipped":     skipped,
		"changed":     false,
	}
	if desired > 0 {
		reasonText := strings.Join(reasons, "；")
		status := fmt.Sprint(a.Current["status"])
		changed := desired != from || status != "Scaling"
		if desired != from {
			if err := applyHPAScale(ctx, a.Current, desired); err != nil {
				return nil, fmt.Errorf("扩缩容目标 %s 至 %d 副本失败: %w", fmt.Sprint(a.Current["target"]), desired, err)
			}
			a.Current["current"] = desired
			a.Current["lastScaleAt"] = now
			a.Current["lastScaleFrom"] = from
			a.Current["lastScaleTo"] = desired
		}
		if changed {
			a.Current["status"] = "Scaling"
			a.Current["lastScaleReason"] = reasonText
			a.Current["evaluatedAt"] = now
			if _, err := a.Save(ctx); err != nil {
				return nil, err
			}
		}
		result["scaled"] = desired != from
		result["to"] = desired
		result["current"] = desired
		result["status"] = "Scaling"
		result["reason"] = reasonText
		result["changed"] = changed
		return result, nil
	}

	status := fmt.Sprint(a.Current["status"])
	changed := false
	if status != "Stable" {
		a.Current["status"] = "Stable"
		changed = true
	}
	if fmt.Sprint(a.Current["lastScaleReason"]) != stableReason {
		changed = true
	}
	a.Current["current"] = from
	if changed {
		a.Current["lastScaleReason"] = stableReason
		a.Current["evaluatedAt"] = now
		if _, err := a.Save(ctx); err != nil {
			return nil, err
		}
	}
	result["scaled"] = false
	result["to"] = from
	result["current"] = from
	result["status"] = "Stable"
	result["reason"] = stableReason
	result["changed"] = changed
	return result, nil
}

// evaluateAllHPAs 逐条评估全部带指标策略的 HPA；每条记录有独立的超时，避免个别目标不可达拖垮整轮评估。
func evaluateAllHPAs(ctx context.Context, conn *sql.DB) (bool, error) {
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `config_hpas`")
	if err != nil {
		return false, err
	}
	type record struct {
		id   uint64
		data map[string]any
	}
	records := make([]record, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		if _, ok := data["metrics"].([]any); !ok {
			continue
		}
		records = append(records, record{id: id, data: data})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	anyChanged := false
	deadline := time.Now().Add(2 * time.Minute)
	for _, rec := range records {
		if time.Now().After(deadline) {
			logger.Printf("[config] 本轮 HPA 评估超出时间预算，剩余记录延后到下一轮")
			break
		}
		actx := &crud.ActionContext{
			DB:        conn,
			Module:    "config",
			Resource:  "hpas",
			Table:     "config_hpas",
			NameField: "name",
			ID:        rec.id,
			Body:      map[string]any{},
			Current:   rec.data,
		}
		recCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		res, err := evaluateHPA(recCtx, actx)
		cancel()
		if err != nil {
			logger.Printf("[config] 自动评估 HPA 失败 id=%d: %v", rec.id, err)
			continue
		}
		if changed, _ := res["changed"].(bool); changed {
			anyChanged = true
		}
	}
	return anyChanged, nil
}

func hpaAutoEvaluateLoop(conn *sql.DB) {
	interval := 30 * time.Second
	if raw := config.Get("HPA_EVAL_INTERVAL", ""); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d >= time.Second {
			interval = d
		}
	}
	cacheClient := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	logger.Printf("[config] HPA 自动评估已启动，间隔 %s", interval)
	for range ticker.C {
		changed, err := evaluateAllHPAs(context.Background(), conn)
		if err != nil {
			logger.Printf("[config] HPA 自动评估失败: %v", err)
			continue
		}
		if changed {
			cacheClient.Bump(context.Background(), "kcloudde:crud:config_hpas:ver")
		}
	}
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	registerLiveResources(h)
	h.GET("/api/config/project-resources", projectResourcesListHandler)
	h.POST("/api/config/project-resources", projectResourcesCreateHandler)
	h.PUT("/api/config/project-resources/:kind/:namespace/:name", projectResourcesItemHandler)
	h.DELETE("/api/config/project-resources/:kind/:namespace/:name", projectResourcesItemHandler)
	h.POST("/api/config/serviceaccounts/token", serviceAccountTokenHandler)
	go hpaAutoEvaluateLoop(conn)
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
		Actions: map[string]crud.ActionFunc{
			"evaluate": evaluateHPA,
		},
	},
}

func main() {
	if err := crud.Serve("config", "127.0.0.1:9005", resources, start); err != nil {
		logger.Fatal(err)
	}
}
