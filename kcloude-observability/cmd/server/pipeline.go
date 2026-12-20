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
func storeLogEntry(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, es *search.Client, entry map[string]any) error {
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
	docID := textOr(entry["id"], "")
	if docID == "" {
		docID = fmt.Sprintf("log-%d", time.Now().UnixNano())
		entry["id"] = docID
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "INSERT INTO `observability_logs` (name, data) VALUES (?, ?)", pod, raw); err != nil {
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
		return err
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
		response.OK(c, map[string]any{"ingested": true})
	}
}

func queryPrometheus(ctx context.Context, expr string) (float64, bool, error) {
	promURL := strings.TrimRight(strings.TrimSpace(config.Get("PROMETHEUS_URL", "")), "/")
	if promURL == "" {
		return 0, false, fmt.Errorf("未配置 PROMETHEUS_URL")
	}
	if strings.TrimSpace(expr) == "" {
		return 0, false, fmt.Errorf("告警表达式为空")
	}
	endpoint := promURL + "/api/v1/query?query=" + url.QueryEscape(expr)
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, false, err
	}
	resp, err := prometheusHTTPClient.Do(req)
	if err != nil {
		return 0, false, fmt.Errorf("请求 Prometheus 失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return 0, false, fmt.Errorf("Prometheus 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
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
		return 0, false, fmt.Errorf("解析 Prometheus 响应失败: %w", err)
	}
	if parsed.Status != "success" {
		return 0, false, fmt.Errorf("Prometheus 查询失败: %s", parsed.Error)
	}
	parseValue := func(raw any) (float64, bool) {
		arr, ok := raw.([]any)
		if !ok || len(arr) < 2 {
			return 0, false
		}
		s := fmt.Sprint(arr[1])
		v, err := strconv.ParseFloat(s, 64)
		return v, err == nil
	}
	if parsed.Data.ResultType == "scalar" || parsed.Data.ResultType == "string" {
		var arr []any
		if err := json.Unmarshal(parsed.Data.Result, &arr); err != nil {
			return 0, false, fmt.Errorf("解析 Prometheus 标量失败: %w", err)
		}
		if v, ok := parseValue(arr); ok {
			return v, true, nil
		}
		return 0, false, nil
	}
	var list []map[string]any
	if err := json.Unmarshal(parsed.Data.Result, &list); err != nil {
		return 0, false, fmt.Errorf("解析 Prometheus 向量失败: %w", err)
	}
	maxValue := 0.0
	found := false
	for _, item := range list {
		if v, ok := parseValue(item["value"]); ok {
			found = true
			if v > maxValue {
				maxValue = v
			}
		}
	}
	return maxValue, found, nil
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
		rules = append(rules, ruleRec{id: id, data: data})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	now := time.Now()
	nowText := now.Format("2006-01-02 15:04:05")
	for _, rec := range rules {
		rule := textOr(rec.data["name"], fmt.Sprintf("rule-%d", rec.id))
		expr := textOr(rec.data["expr"], "")
		if expr == "" {
			continue
		}
		if silenced := textOr(rec.data["silencedUntil"], ""); silenced != "" {
			if t, err := time.Parse("2006-01-02 15:04:05", silenced); err == nil && t.After(now) {
				continue
			}
		}
		scopedExpr := expr
		if cluster := textOr(rec.data["cluster"], ""); cluster != "" && cluster != "全局" && !strings.Contains(expr, cluster) {
			scopedExpr = fmt.Sprintf(`label_replace((%s), "kcloudde_cluster", %q, "", "")`, expr, cluster)
		}
		maxValue, found, err := queryPrometheus(ctx, scopedExpr)
		if err != nil {
			logger.Printf("[observability] 评估告警规则 %s 失败: %v", rule, err)
			continue
		}
		firing := found && maxValue > 0
		status := textOr(rec.data["status"], "Normal")
		// 规则可配置持续时长；首次命中先进入 Pending，持续到期后才真正 Firing。
		forDuration := parseAlertFor(textOr(rec.data["for"], "0"))
		if firing && status != "Firing" && forDuration > 0 {
			pendingSince := textOr(rec.data["pendingSince"], "")
			if pendingSince == "" {
				rec.data["pendingSince"] = nowText
				rec.data["status"] = "Pending"
				rec.data["evaluatedAt"] = nowText
				if err := updateRowData(ctx, conn, "observability_alert_rules", rec.id, rec.data); err != nil {
					logger.Printf("[observability] 更新告警规则 %s 失败: %v", rule, err)
				}
				continue
			}
			if t, err := time.Parse("2006-01-02 15:04:05", pendingSince); err == nil && now.Sub(t) < forDuration {
				continue
			}
		}
		if !firing && status == "Pending" {
			delete(rec.data, "pendingSince")
			rec.data["status"] = "Normal"
			rec.data["evaluatedAt"] = nowText
			_ = updateRowData(ctx, conn, "observability_alert_rules", rec.id, rec.data)
			continue
		}
		if firing {
			delete(rec.data, "pendingSince")
			lastTriggered := textOr(rec.data["lastTriggered"], "")
			needNewEvent := status != "Firing"
			if !needNewEvent && lastTriggered != "" {
				if t, err := time.Parse("2006-01-02 15:04:05", lastTriggered); err == nil && now.Sub(t) >= 5*time.Minute {
					needNewEvent = true
				}
			}
			if needNewEvent {
				eventID := fmt.Sprintf("alert-%s-%d", rule, now.UnixNano())
				cluster := textOr(rec.data["cluster"], "全局")
				event := map[string]any{
					"id":       eventID,
					"rule":     rule,
					"target":   cluster,
					"cluster":  cluster,
					"time":     nowText,
					"severity": textOr(rec.data["severity"], "警告"),
					"value":    fmt.Sprintf("%.2f", maxValue),
					"status":   "Firing",
					"source":   "evaluator",
				}
				rawEvent, _ := json.Marshal(event)
				if _, err := conn.ExecContext(ctx, "INSERT INTO `observability_alert_events` (name, data) VALUES (?, ?)", eventID, rawEvent); err != nil {
					logger.Printf("[observability] 写入告警事件失败: %v", err)
				} else if cacheClient != nil {
					cacheClient.Bump(ctx, "kcloudde:crud:observability_alert_events:ver")
				}
				producer.Publish(rule, map[string]any{
					"id":       eventID,
					"type":     "alert",
					"rule":     rule,
					"target":   cluster,
					"cluster":  cluster,
					"severity": textOr(rec.data["severity"], "警告"),
					"value":    fmt.Sprintf("%.2f", maxValue),
					"status":   "Firing",
					"time":     nowText,
				})
				go notifyAlertChannels(rule, textOr(rec.data["severity"], "警告"), cluster, maxValue, nowText, textOr(rec.data["channel"], ""))
			}
			rec.data["status"] = "Firing"
			rec.data["lastTriggered"] = nowText
			rec.data["lastValue"] = fmt.Sprintf("%.2f", maxValue)
			rec.data["evaluatedAt"] = nowText
			if err := updateRowData(ctx, conn, "observability_alert_rules", rec.id, rec.data); err != nil {
				logger.Printf("[observability] 更新告警规则 %s 失败: %v", rule, err)
			} else if cacheClient != nil {
				cacheClient.Bump(ctx, "kcloudde:crud:observability_alert_rules:ver")
			}
		} else if status == "Firing" {
			rec.data["status"] = "Normal"
			rec.data["lastResolvedAt"] = nowText
			rec.data["evaluatedAt"] = nowText
			if err := updateRowData(ctx, conn, "observability_alert_rules", rec.id, rec.data); err != nil {
				logger.Printf("[observability] 更新告警规则 %s 失败: %v", rule, err)
			} else if cacheClient != nil {
				cacheClient.Bump(ctx, "kcloudde:crud:observability_alert_rules:ver")
			}
		}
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
			evalCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := evaluateAlertRules(evalCtx, conn, cacheClient, producer)
			cancel()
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
		lines = append(lines, fmt.Sprintf("测试结果: 条件已命中，当前值 %.2f", maxValue))
	} else {
		lines = append(lines, "测试结果: 条件未命中")
	}
	return map[string]any{"name": name, "expr": expr, "value": maxValue, "lines": lines}, nil
}

func alertRuleSilenceAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	a.Current["status"] = "Normal"
	a.Current["silencedUntil"] = time.Now().Add(time.Hour).Format("2006-01-02 15:04:05")
	return a.Save(ctx)
}

// notifyAlertChannels 将新产生的告警事件推送到系统配置的通知渠道（best effort）。
func notifyAlertChannels(rule, severity, cluster string, value float64, at, channel string) {
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/")
	if target == "" {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"title":   "告警触发: " + rule,
		"channel": channel,
		"content": fmt.Sprintf("规则: %s\n集群: %s\n级别: %s\n当前值: %.2f\n时间: %s",
			rule, cluster, severity, value, at),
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
