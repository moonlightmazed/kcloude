package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/mq"
	"kcloude/kcloude-common/response"
	"kcloude/kcloude-common/search"
)

var prometheusHTTPClient = &http.Client{Timeout: 5 * time.Second}

func nowString() string {
	return time.Now().Format("2006-01-02 15:04:05")
}

func parseAlertFor(raw string) time.Duration {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" || raw == "0" || raw == "-" {
		return 0
	}
	if strings.Contains(raw, "分") {
		var n float64
		_, _ = fmt.Sscanf(raw, "%f", &n)
		return time.Duration(n * float64(time.Minute))
	}
	if strings.Contains(raw, "秒") {
		var n float64
		_, _ = fmt.Sscanf(raw, "%f", &n)
		return time.Duration(n * float64(time.Second))
	}
	if d, err := time.ParseDuration(raw); err == nil {
		return d
	}
	return 0
}

// storeLogEntry 将一条日志写入 MySQL，并在配置 ES 时异步双写。
// name 列必须使用全局唯一的日志 id：observability_logs 在 name 上有唯一约束，
// 若用 Pod 名作为 name，每个 Pod 只能保存一条日志，后续写入全部因唯一键冲突失败。
func storeLogEntry(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, es *search.Client, entry map[string]any) error {
	return storeLogEntryWithExecutor(ctx, conn, cacheClient, es, entry)
}

type logSQLExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func storeLogEntryWithExecutor(ctx context.Context, executor logSQLExecutor, cacheClient *cache.Client, es *search.Client, input map[string]any) error {
	entry := normalizeLogEntry(input)
	pod := textOr(entry["pod"], "")
	msg := textOr(entry["msg"], "")
	if pod == "" || msg == "" {
		return fmt.Errorf("日志缺少 pod 或 msg 字段")
	}
	entry["pod"] = pod
	entry["msg"] = msg
	entry["time"] = textOr(entry["time"], nowString())
	entry["level"] = strings.ToUpper(textOr(entry["level"], "INFO"))
	if _, ok := entry["cluster"]; !ok {
		entry["cluster"] = ""
	}
	docID := strings.TrimSpace(textOr(entry["id"], ""))
	if docID == "" {
		docID = fmt.Sprintf("log-%d", time.Now().UnixNano())
	}
	entry["id"] = docID
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if _, err := executor.ExecContext(ctx, "INSERT INTO `observability_logs` (name, data) VALUES (?, ?)", docID, raw); err != nil {
		if crud.IsDuplicateKeyError(err) {
			// 重复投递的日志按幂等处理，不能让消费位点卡在这里。
			return nil
		}
		return err
	}
	if cacheClient != nil {
		cacheClient.Bump(ctx, "kcloudde:crud:observability_logs:ver")
	}
	if es != nil {
		doc := map[string]any{}
		for k, v := range entry {
			doc[k] = v
		}
		doc["id"] = docID
		go func() {
			idxCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := es.IndexDoc(idxCtx, docID, doc); err != nil {
				logger.Printf("[observability] 日志写入 ES 失败: %v", err)
			}
		}()
	}
	return nil
}

func consumeLogMessage(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, es *search.Client, raw []byte) error {
	entry := map[string]any{}
	if err := json.Unmarshal(raw, &entry); err != nil {
		logger.Printf("[observability] 日志消息格式错误: %v", err)
		return nil
	}
	if err := storeLogEntry(ctx, conn, cacheClient, es, entry); err != nil {
		logger.Printf("[observability] 写入日志失败: %v", err)
		return err
	}
	return nil
}

func logIngestHandler(conn *sql.DB, cacheClient *cache.Client, es *search.Client) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		raw, err := c.Body()
		if err != nil || len(raw) == 0 {
			response.Fail(c, http.StatusBadRequest, "请求体不能为空")
			return
		}
		entry := map[string]any{}
		if err := json.Unmarshal(raw, &entry); err != nil || entry == nil {
			response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
			return
		}
		if err := storeLogEntry(ctx, conn, cacheClient, es, entry); err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		response.OK(c, map[string]any{"ingested": true, "id": entry["id"]})
	}
}

// promSeries 是 Prometheus 即时查询返回的一条序列。
type promSeries struct {
	Labels map[string]string
	Value  float64
}

// prometheusClusterLabel 返回规则按集群过滤时使用的集群标签名，默认 cluster，可用 PROMETHEUS_CLUSTER_LABEL 指定。
func prometheusClusterLabel() string {
	if v := strings.TrimSpace(config.Get("PROMETHEUS_CLUSTER_LABEL", "")); v != "" {
		return v
	}
	return "cluster"
}

// queryPrometheusSeries 执行即时查询并返回全部序列；标量结果作为一条无标签序列返回。
func queryPrometheusSeries(ctx context.Context, expr string) ([]promSeries, error) {
	promURL := strings.TrimRight(strings.TrimSpace(config.Get("PROMETHEUS_URL", "")), "/")
	if promURL == "" {
		return nil, fmt.Errorf("未配置 PROMETHEUS_URL")
	}
	if strings.TrimSpace(expr) == "" {
		return nil, fmt.Errorf("告警表达式为空")
	}
	endpoint := promURL + "/api/v1/query?query=" + url.QueryEscape(expr)
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := prometheusHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 Prometheus 失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Prometheus 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析 Prometheus 响应失败: %w", err)
	}
	if parsed.Status != "success" {
		return nil, fmt.Errorf("Prometheus 查询失败: %s", parsed.Error)
	}
	parseValue := func(raw any) (float64, bool) {
		arr, ok := raw.([]any)
		if !ok || len(arr) < 2 {
			return 0, false
		}
		v, err := strconv.ParseFloat(fmt.Sprint(arr[1]), 64)
		return v, err == nil
	}
	if parsed.Data.ResultType == "scalar" || parsed.Data.ResultType == "string" {
		var arr []any
		if err := json.Unmarshal(parsed.Data.Result, &arr); err != nil {
			return nil, fmt.Errorf("解析 Prometheus 标量失败: %w", err)
		}
		if v, ok := parseValue(arr); ok {
			return []promSeries{{Value: v}}, nil
		}
		return nil, nil
	}
	var list []struct {
		Metric map[string]string `json:"metric"`
		Value  []any             `json:"value"`
	}
	if err := json.Unmarshal(parsed.Data.Result, &list); err != nil {
		return nil, fmt.Errorf("解析 Prometheus 向量失败: %w", err)
	}
	out := make([]promSeries, 0, len(list))
	for _, item := range list {
		if v, ok := parseValue(item.Value); ok {
			out = append(out, promSeries{Labels: item.Metric, Value: v})
		}
	}
	return out, nil
}

// queryPrometheus 返回查询结果中的最大值，保持原有的“取最大值”判断语义。
func queryPrometheus(ctx context.Context, expr string) (float64, bool, error) {
	series, err := queryPrometheusSeries(ctx, expr)
	if err != nil {
		return 0, false, err
	}
	return maxSeries(series), len(series) > 0, nil
}

func maxSeries(series []promSeries) float64 {
	maxValue := 0.0
	for _, s := range series {
		if s.Value > maxValue {
			maxValue = s.Value
		}
	}
	return maxValue
}

// scopeSeriesByCluster 只保留集群标签等于指定集群的序列；返回 hasLabel=false 表示指标没有集群标签，无法按集群区分。
func scopeSeriesByCluster(series []promSeries, cluster string) (filtered []promSeries, hasLabel bool) {
	label := prometheusClusterLabel()
	for _, s := range series {
		value, ok := s.Labels[label]
		if !ok {
			continue
		}
		hasLabel = true
		if value == cluster {
			filtered = append(filtered, s)
		}
	}
	return filtered, hasLabel
}

var warnedUnscopedRules sync.Map

// alertRepeatInterval 返回持续告警时重复产生事件/通知的最小间隔，默认 30 分钟。
func alertRepeatInterval() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(config.Get("ALERT_REPEAT_INTERVAL", "30m"))); err == nil && d > 0 {
		return d
	}
	return 30 * time.Minute
}

func updateRowData(ctx context.Context, conn *sql.DB, table string, id uint64, data map[string]any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	name := textOr(data["name"], textOr(data["id"], ""))
	_, err = conn.ExecContext(ctx, fmt.Sprintf("UPDATE `%s` SET name = ?, data = ? WHERE id = ?", table), name, raw, id)
	return err
}

// resolveAlertEvents 把该规则仍处于告警中的事件标记为已恢复，避免告警列表里残留永远不恢复的告警。
func resolveAlertEvents(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, rule, nowText string) {
	if _, err := conn.ExecContext(ctx,
		"UPDATE `observability_alert_events` SET data = JSON_SET(data, '$.status', 'Resolved', '$.resolvedAt', ?) "+
			"WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.rule')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) IN ('Firing', 'Pending')",
		nowText, rule,
	); err != nil {
		logger.Printf("[observability] 更新告警事件为已恢复失败: %v", err)
		return
	}
	if cacheClient != nil {
		cacheClient.Bump(ctx, "kcloudde:crud:observability_alert_events:ver")
	}
}

func evaluateAlertRules(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, producer *mq.Producer) error {
	if strings.TrimSpace(config.Get("PROMETHEUS_URL", "")) == "" {
		return fmt.Errorf("未配置 PROMETHEUS_URL")
	}
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `observability_alert_rules` ORDER BY id")
	if err != nil {
		return err
	}
	type ruleRec struct {
		id   uint64
		data map[string]any
	}
	rules := make([]ruleRec, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		if shouldSkipLocalAlertEvaluation(data) {
			continue
		}
		rules = append(rules, ruleRec{id: id, data: data})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, rec := range rules {
		// 每条规则独立超时：Prometheus 偶发变慢时不应拖垮其它规则的评估。
		ruleCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		err := evaluateAlertRule(ruleCtx, conn, cacheClient, producer, rec.id, rec.data)
		cancel()
		if err != nil {
			logger.Printf("[observability] 评估告警规则 %s 失败: %v", textOr(rec.data["name"], ""), err)
		}
	}
	return nil
}

func evaluateAlertRule(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, producer *mq.Producer, id uint64, data map[string]any) error {
	now := time.Now()
	nowText := now.Format("2006-01-02 15:04:05")
	rule := textOr(data["name"], fmt.Sprintf("rule-%d", id))
	expr := textOr(data["expr"], "")
	if expr == "" {
		return nil
	}
	if silenced := textOr(data["silencedUntil"], ""); silenced != "" {
		if t, err := time.Parse("2006-01-02 15:04:05", silenced); err == nil && t.After(now) {
			return nil
		}
	}
	series, err := queryPrometheusSeries(ctx, expr)
	if err != nil {
		return err
	}
	cluster := textOr(data["cluster"], "")
	if cluster == "" {
		cluster = "全局"
	}
	namespace := textOr(data["namespace"], "")
	if cluster != "全局" {
		// 按集群标签过滤序列；给表达式加一个固定标签并不能限定集群，之前“所有集群一起告警”的问题由此而来。
		if filtered, hasLabel := scopeSeriesByCluster(series, cluster); hasLabel {
			series = filtered
		} else if _, warned := warnedUnscopedRules.Load(rule); !warned {
			warnedUnscopedRules.Store(rule, true)
			logger.Printf("[observability] 规则 %s 指定了集群 %s，但指标没有 %q 标签，无法按集群区分，将按全局序列评估",
				rule, cluster, prometheusClusterLabel())
		}
	}
	if namespace != "" {
		if filtered, hasLabel := scopeSeriesByNamespace(series, namespace); hasLabel {
			series = filtered
		} else if _, warned := warnedUnscopedRules.Load(rule + "|ns"); !warned {
			warnedUnscopedRules.Store(rule+"|ns", true)
			logger.Printf("[observability] 规则 %s 指定了 namespace %s，但指标没有 namespace 标签，无法按命名空间区分，将按全局序列评估",
				rule, namespace)
		}
	}
	firing := len(series) > 0 && maxSeries(series) > 0
	status := textOr(data["status"], "Normal")
	// 规则可配置持续时长；首次命中先进入 Pending，持续到期后才真正 Firing。
	forDuration := parseAlertFor(textOr(data["for"], "0"))
	if firing && status != "Firing" && forDuration > 0 {
		pendingSince := textOr(data["pendingSince"], "")
		if pendingSince == "" {
			data["pendingSince"] = nowText
			data["status"] = "Pending"
			data["evaluatedAt"] = nowText
			return updateRowData(ctx, conn, "observability_alert_rules", id, data)
		}
		if t, err := time.Parse("2006-01-02 15:04:05", pendingSince); err == nil && now.Sub(t) < forDuration {
			return nil
		}
	}
	if !firing && status == "Pending" {
		delete(data, "pendingSince")
		data["status"] = "Normal"
		data["evaluatedAt"] = nowText
		return updateRowData(ctx, conn, "observability_alert_rules", id, data)
	}
	if firing {
		delete(data, "pendingSince")
		// lastTriggered 记录本轮告警的首次触发时间；重复通知的间隔按上一次事件时间 lastEventAt 计算。
		// 之前每次评估都覆盖 lastTriggered，导致“持续告警 5 分钟后重复通知”永远不会发生。
		needNewEvent := status != "Firing"
		if lastEventAt := textOr(data["lastEventAt"], ""); !needNewEvent && lastEventAt != "" {
			if t, err := time.Parse("2006-01-02 15:04:05", lastEventAt); err == nil && now.Sub(t) >= alertRepeatInterval() {
				needNewEvent = true
			}
		}
		if needNewEvent {
			eventID := fmt.Sprintf("alert-%s-%d", rule, now.UnixNano())
			severity := textOr(data["severity"], "警告")
			value := fmt.Sprintf("%.2f", maxSeries(series))
			event := map[string]any{
				"id":        eventID,
				"rule":      rule,
				"target":    cluster,
				"cluster":   cluster,
				"namespace": namespace,
				"time":      nowText,
				"severity":  severity,
				"value":     value,
				"status":    "Firing",
				"source":    "evaluator",
			}
			rawEvent, _ := json.Marshal(event)
			if _, err := conn.ExecContext(ctx, "INSERT INTO `observability_alert_events` (name, data) VALUES (?, ?)", eventID, rawEvent); err != nil {
				logger.Printf("[observability] 写入告警事件失败: %v", err)
			} else if cacheClient != nil {
				cacheClient.Bump(ctx, "kcloudde:crud:observability_alert_events:ver")
			}
			producer.Publish(rule, map[string]any{
				"id":        eventID,
				"type":      "alert",
				"rule":      rule,
				"target":    cluster,
				"cluster":   cluster,
				"namespace": namespace,
				"severity":  severity,
				"value":     value,
				"status":    "Firing",
				"time":      nowText,
			})
			go notifyAlertChannels(rule, severity, cluster, namespace, value, nowText, textOr(data["channel"], ""), "告警触发")
			data["lastEventAt"] = nowText
			data["lastEventID"] = eventID
			if status != "Firing" {
				data["lastTriggered"] = nowText
			}
		}
		data["status"] = "Firing"
		data["lastValue"] = fmt.Sprintf("%.2f", maxSeries(series))
		data["evaluatedAt"] = nowText
		if err := updateRowData(ctx, conn, "observability_alert_rules", id, data); err != nil {
			return err
		}
		if cacheClient != nil {
			cacheClient.Bump(ctx, "kcloudde:crud:observability_alert_rules:ver")
		}
		return nil
	}
	if status == "Firing" {
		data["status"] = "Normal"
		delete(data, "pendingSince")
		data["lastResolvedAt"] = nowText
		data["evaluatedAt"] = nowText
		if err := updateRowData(ctx, conn, "observability_alert_rules", id, data); err != nil {
			return err
		}
		if cacheClient != nil {
			cacheClient.Bump(ctx, "kcloudde:crud:observability_alert_rules:ver")
		}
		// 条件恢复后要把事件标记为已恢复并发送恢复通知，否则告警列表里会永远挂着 Firing。
		resolveAlertEvents(ctx, conn, cacheClient, rule, nowText)
		if lastID := textOr(data["lastEventID"], ""); lastID != "" {
			producer.Publish(rule, map[string]any{
				"id": lastID, "type": "alert", "rule": rule, "cluster": cluster,
				"status": "Resolved", "time": nowText, "resolvedAt": nowText,
				"severity": textOr(data["severity"], "警告"),
			})
		}
		go notifyAlertChannels(rule, textOr(data["severity"], "警告"), cluster, namespace, "0", nowText, textOr(data["channel"], ""), "告警恢复")
	}
	return nil
}

func alertEvaluationLoop(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, producer *mq.Producer, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// 超时在每条规则内部控制，这里不再给整轮评估设置很短的总预算。
			err := evaluateAlertRules(ctx, conn, cacheClient, producer)
			if err != nil {
				logger.Printf("[observability] 告警规则评估失败: %v", err)
			}
		}
	}
}

func alertRuleTestAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := textOr(a.Current["name"], "")
	expr := textOr(a.Current["expr"], "")
	cluster := textOr(a.Current["cluster"], "")
	severity := textOr(a.Current["severity"], "")
	status := textOr(a.Current["status"], "Normal")
	maxValue, found, err := queryPrometheus(ctx, expr)
	if err != nil {
		return nil, err
	}
	lines := []string{
		fmt.Sprintf("规则: %s", name),
		fmt.Sprintf("表达式: %s", expr),
		fmt.Sprintf("适用集群: %s · 级别: %s · 当前状态: %s", cluster, severity, status),
	}
	if found && maxValue > 0 {
		lines = append(lines, fmt.Sprintf("测试结果: 条件已命中，当前最大值 %.2f", maxValue))
	} else {
		lines = append(lines, "测试结果: 条件未命中")
	}
	return map[string]any{"name": name, "expr": expr, "value": maxValue, "lines": lines}, nil
}

func alertRuleSilenceAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	// 静默只抑制后续通知，不改变规则的评估状态；把它直接写成 Normal 会让规则在下一轮被当作“新触发”。
	a.Current["silencedUntil"] = time.Now().Add(time.Hour).Format("2006-01-02 15:04:05")
	return a.Save(ctx)
}

// notifyAlertChannels 将告警触发/恢复推送到系统配置的通知渠道（best effort）。
func scopeSeriesByNamespace(series []promSeries, namespace string) (filtered []promSeries, hasLabel bool) {
	for _, item := range series {
		value, ok := item.Labels["namespace"]
		if !ok {
			continue
		}
		hasLabel = true
		if value == namespace {
			filtered = append(filtered, item)
		}
	}
	return filtered, hasLabel
}

func notifyAlertChannels(rule, severity, cluster, namespace, value, at, channel, title string) {
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/")
	if target == "" {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"title":     title + ": " + rule,
		"channel":   channel,
		"cluster":   cluster,
		"namespace": namespace,
		"actor":     "system",
		"content": fmt.Sprintf("规则: %s\n集群: %s\n命名空间: %s\n级别: %s\n当前值: %s\n时间: %s",
			rule, cluster, namespace, severity, value, at),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target+"/internal/notify", strings.NewReader(string(payload)))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		logger.Printf("[observability] 推送告警通知失败: %v", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		logger.Printf("[observability] 推送告警通知返回 HTTP %d", resp.StatusCode)
	}
}
