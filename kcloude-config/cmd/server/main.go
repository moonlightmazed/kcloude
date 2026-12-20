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

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

func diffValue(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// configDiff 对比当前 ConfigMap 元数据与上一版本快照。
func configDiff(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	current := map[string]any{}
	for k, v := range a.Current {
		if k != "_id" && k != "previous" && k != "history" {
			current[k] = v
		}
	}
	previous := map[string]any{}
	if stored, ok := a.Current["previous"].(map[string]any); ok {
		for k, v := range stored {
			previous[k] = v
		}
	} else {
		for k, v := range current {
			previous[k] = v
		}
		if keys, ok := crud.Int(a.Current, "keys"); ok {
			if keys > 0 {
				previous["keys"] = keys - 1
			} else {
				previous["keys"] = 0
			}
		}
	}
	fieldSet := map[string]bool{}
	for k := range current {
		fieldSet[k] = true
	}
	for k := range previous {
		fieldSet[k] = true
	}
	fields := make([]string, 0, len(fieldSet))
	for k := range fieldSet {
		fields = append(fields, k)
	}
	sort.Strings(fields)
	name := diffValue(a.Current["name"])
	changes := make([]map[string]any, 0)
	lines := []string{
		fmt.Sprintf("--- %s（上一版本）", name),
		fmt.Sprintf("+++ %s（当前版本）", name),
	}
	for _, k := range fields {
		before := diffValue(previous[k])
		after := diffValue(current[k])
		if before == after {
			continue
		}
		changes = append(changes, map[string]any{"field": k, "before": previous[k], "after": current[k]})
		lines = append(lines, fmt.Sprintf("- %s: %s", k, before), fmt.Sprintf("+ %s: %s", k, after))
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
func evaluateHPA(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := fmt.Sprint(a.Current["name"])
	from := intOf(a.Current["current"])
	minV := intOf(a.Current["min"])
	maxV := intOf(a.Current["max"])
	if minV < 1 || maxV < minV {
		return nil, fmt.Errorf("HPA 副本范围无效：要求 1 <= min <= max")
	}
	rawMetrics, _ := a.Current["metrics"].([]any)
	reasons := make([]string, 0)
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
			return nil, fmt.Errorf("指标 %s 暂无真实采集数据（metrics-server 未安装或目标不可达），不能用静态填值触发扩缩容", metricType)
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
	result := map[string]any{
		"name":        name,
		"from":        from,
		"evaluatedAt": now,
		"triggered":   len(reasons) > 0,
		"reasons":     reasons,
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
	if _, ok := a.Current["lastScaleReason"]; !ok {
		changed = true
	}
	if changed {
		a.Current["lastScaleReason"] = "所有指标未超过阈值"
		a.Current["evaluatedAt"] = now
		if _, err := a.Save(ctx); err != nil {
			return nil, err
		}
	}
	result["scaled"] = false
	result["to"] = from
	result["current"] = from
	result["status"] = "Stable"
	result["reason"] = "所有指标未超过阈值"
	result["changed"] = changed
	return result, nil
}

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
	for _, rec := range records {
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
		res, err := evaluateHPA(ctx, actx)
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
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		changed, err := evaluateAllHPAs(ctx, conn)
		cancel()
		if err != nil {
			logger.Printf("[config] HPA 自动评估失败: %v", err)
			continue
		}
		if changed {
			cacheClient.Bump(context.Background(), "kcloudde:crud:config_hpas:ver")
		}
	}
}

func start(_ *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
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
		Hidden:        []string{"data", "binaryData"},
		BeforeCreate:  configMapBeforeCreate,
		BeforeUpdate:  configMapBeforeUpdate,
		BeforeDelete:  configMapBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"diff": configDiff,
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
